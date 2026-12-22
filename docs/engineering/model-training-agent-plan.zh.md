# AIModel 模型训练智能体与跨机 GPU 训练服务规划设计文档

- **文档状态**：规划稿，D1–D5 已锁定，待所有者审核后实施
- **日期**：2026-12-22
- **关联目录**：`server/internal/service/`、`server/internal/handler/`、`server/internal/trainingexec/`、`server/pkg/mcptools/`、`server/pkg/agentpolicy/`、`server/pkg/annotation/`、`packages/core/`、`packages/views/`、`deploy/harness/`
- **目标文件**：`docs/engineering/model-training-agent-plan.zh.md`
- **基线文档**：`docs/engineering/dataset-processing-tools-plan.zh.md`、`docs/engineering/shared-mcp-and-agent-capability-boundary-plan.zh.md`

本文只定义架构、数据契约、接口和分阶段实施方案。本轮不修改业务源码、迁移文件、部署文件或环境文件。

---

## 1. 背景、目标与决策锁定

### 1.1 背景与目标

当前平台已经具备以下可复用能力。

- 资产目录使用 `asset`、`asset_version`、`asset_file`、`asset_relation` 管理数据集和模型文件。
- 人工标注闭环可以将审核通过的 2D 标注发布为 `published + verified + review_status=approved` 数据集版本。
- `server/pkg/annotation/export_yolo.go` 已实现 YOLO 检测和 YOLO 实例分割标签导出。
- 既有 `asset_training_run`、`asset_training_approval`、`asset_evaluation` 和 `server/internal/trainingexec/` 继续服务旧的本地训练协议。V1 远程训练服务复用资产目录原语、`assetstore.Store`、对象收据、血缘、审计和评估表，并与旧协议解耦。
- `infer-runner` 以只读方式挂载资产对象目录，通过 `POST /v1/infer-batch` 接受 `weights_object_key`、类别列表、任务形态和推理参数。
- `mcp-tools` 已是无状态的 Streamable HTTP MCP 服务，并由宿主机 `23000` 端口上的 `proxy` 统一转发 `/mcp/`。

本方案补齐模型训练智能体、远程 GPU Worker、训练任务调度、YOLO 产物发布以及训练结果实时同步，形成下面的闭环。

1. 数据与标注智能体完成审核并发布 `approved` 数据集版本。
2. 模型训练智能体读取数据集、模型资产和算力节点状态，生成训练提案。
3. 人类在工单或会话卡片中确认提案，提案才进入 `queued` 并占用 GPU。
4. 远程 `training-worker` 通过出站连接领取任务，使用 NVIDIA Docker 容器完成 YOLO 训练、评估和 ONNX 导出。
5. 控制面校验训练产物，发布 `asset.kind='model'`，写入关系和评估指标。
6. 已发布且已校验的 ONNX 模型直接被 `infer-runner` 预标注流程发现和加载。
7. 低置信度结果和错误样本回流到标注工单，形成下一轮数据迭代。

### 1.2 D1–D5 决策锁定表

| 编号 | 已确认决策 | 本文落地方式 |
| --- | --- | --- |
| D1 | V1 聚焦 YOLO 系列，支持 2D 目标检测和实例分割，自动导出 ONNX | 只开放 `yolo_detect`、`yolo_seg`，模型规格限制为 `yolo11n/s/m/l` 和 `yolov8n/s/m/l`。训练输出必须包含 `best.onnx`，并按 `infer-runner` 契约登记为 `role='weights'`。 |
| D2 | 采用 Outbound Pull 轻量 `training-worker` 与 NVIDIA Docker | Worker 不接受平台入站连接。节点主动注册、心跳、Claim、续租、上报指标和上传产物。一个 GPU 可作为一个独立单卡槽位，`gpu_count > 1` 时原子占用连续空闲 GPU 执行单机 DDP。 |
| D3 | V1 采用中心 `backend` 逐文件受控 HTTP 下载、本地 LRU 缓存和分片回传 | 复用资产对象收据与 `ASSET_STORAGE_BACKEND` 抽象。第一阶段不新增对象存储基础设施，后续可演进到 MinIO 或 S3 预签名直传。 |
| D4 | 智能体严格走提案与人工确认门控 | 智能体只能创建 `proposed` 提案和读取状态，不能调用确认或直接入队路由。人类在工单或会话卡片确认后才转为 `queued`。人类在数据集详情页主动发起时支持 `auto_queue=true`。 |
| D5 | 远程 GPU 节点独立部署 | 提供独立的 `deploy/training-worker/docker-compose.worker.yml`、`.env.worker.example` 和部署说明。它与主平台 `deploy/harness/compose.yml` 解耦。 |

### 1.3 V1 非目标

- 不开放任意自定义 Python、Shell、Notebook 或容器镜像作为智能体入参。
- 不允许用户从配方中写入任意命令、挂载路径、环境变量、网络地址或 Docker 参数。
- 不引入 Kubernetes、Slurm、Ray 或新的队列基础设施。V1 使用独立的 `TrainingService` 与 Pull Worker 状态机，旧 `trainingexec.Executor` 只继续承载现有本地协议。
- 不支持 3D、视频时序、关键点、OCR、分类、多标签分类和任意视觉模型框架。
- 不允许训练作业直接修改源数据集或覆盖已有模型版本。
- 不将远程 Worker 变成通用主机代理，Worker 只执行签名配方允许的训练容器。
- 不把人工审核结果伪造为模型训练授权。数据集必须满足固定版本、清单摘要和人工审核状态要求。

---

## 2. 整体系统架构与端到端数据闭环

### 2.1 控制面与执行面

```text
┌───────────────────────────────────────────────────────────────────────────┐
│                           AIModel 控制面                                  │
│                                                                           │
│  Web / Desktop UI                  Agent Task                             │
│  ├─ 数据集详情页发起训练            ├─ 模型训练智能体                       │
│  ├─ 提案卡确认                      └─ RemoteMCPBroker                      │
│  ├─ 作业监控页                                     │                        │
│  └─ 训练算力节点设置                               ▼                        │
│                                      proxy :23000                          │
│                                         │                                  │
│         ┌──────────────────────────────┼──────────────────────────────┐   │
│         ▼                              ▼                              ▼   │
│   backend REST                   mcp-tools                         WebSocket│
│   认证、策略、队列、              /mcp/training                    训练事件 │
│   数据集导出、产物接收            /mcp/assets                             │
│         │                              │                                  │
│         ├──────────────┐               └─/mcp/training → DaemonAuth 桥接；  │
│         │                              /mcp/assets → mat_ 短令牌          │
│         ▼              ▼                                                  │
│     Postgres       ASSET_STORAGE_BACKEND                                 │
│  job/worker/metric  本地对象存储，预留 MinIO/S3                           │
│                                                                           │
│  training_job ── asset_version ── asset_evaluation                        │
└──────────────────────────────┬────────────────────────────────────────────┘
                               │ Outbound Pull
                               │ HTTPS，节点令牌，作业短令牌
                               ▼
┌───────────────────────────────────────────────────────────────────────────┐
│                     局域网 GPU 执行面                                     │
│                                                                           │
│  training-worker 守护进程                                                  │
│  ├─ 注册、心跳、NVML/nvidia-smi 上报                                       │
│  ├─ 原子 Claim、租约续期、日志与指标增量                                  │
│  ├─ LRU 数据集缓存                                                        │
│  └─ Docker API / NVIDIA Container Toolkit                                 │
│                │                                                          │
│                ▼                                                          │
│  受限 NVIDIA Docker 训练容器                                               │
│  ├─ 固定 YOLO 运行时镜像                                                   │
│  ├─ 只读输入目录和独立输出目录                                             │
│  ├─ 单卡或 torchrun 单机多卡 DDP                                          │
│  └─ best.pt、best.onnx、报告和评估产物                                    │
└───────────────────────────────────────────────────────────────────────────┘
```

控制面负责身份、权限、提案、队列、数据导出、产物验收、资产发布和审计。执行面只负责硬件探测、容器生命周期和受控训练协议。Worker 不读取数据库，不持有工作空间长期凭据，不调用 MCP，不接受平台入站请求。

### 2.2 端到端数据闭环

```text
数据与标注智能体
    │ 发布 approved 数据集版本
    ▼
训练智能体读取数据集、已有模型、Worker 能力
    │ 只创建 proposed training_job
    ▼
人工确认卡
    │ 确认后 queued，或 UI auto_queue=true 直接 queued
    ▼
backend 选择节点并返回作业短令牌
    │ Worker Pull Claim
    ▼
Worker 校验 manifest，流式下载并命中本地 LRU
    │ 启动固定 YOLO 容器
    ▼
训练、验证、导出 ONNX、生成报告和曲线
    │ 指标与日志增量上报，产物分片上传
    ▼
backend 校验摘要、文件角色和 TRAINING_REPORT.json
    │ 事务创建或复用 model asset 与 asset_version
    ▼
publication_status=published
verification_status=verified
review_status=pending
    │ 写入 derived_from、fine_tuned_from、asset_evaluation
    ▼
infer-runner 通过模型选择器发现 best.onnx
    │ 批量预标注只写 ai_draft
    ▼
难例、低置信度、失败图片回流标注工单
```

### 2.3 不可变不变量

1. 训练输入使用 `asset_version.manifest_digest` 固定身份。源版本发布后不允许原地修改。
2. 训练开始前必须重新验证数据集仍为 `publication_status='published'`、`verification_status='verified'`、`review_status='approved'`，并重新核对清单摘要。
3. Worker 领取到的作业只能由同一 `worker_id + claim_token + lease_until` 更新。旧租约的迟到上报全部丢弃。
4. 作业取消采用请求、确认、终止三个阶段。控制面不会把未收到确认的作业标成成功。
5. 模型文件全部上传、哈希核对、报告解析和指标写入成功后才发布模型版本。
6. 模型版本发布后不允许覆盖文件。重新训练产生新版本和新的资产关系。
7. 智能体只可以提交提案。`confirm`、`auto_queue`、取消确认和模型审核由人类或受控后端流程执行。
8. 所有跨表关系由工作空间条件和应用层事务校验，不新增外键和级联动作。

---

## 3. 模型训练智能体能力规划

### 3.1 内置能力策略 `model-training-v1`

下面是新增内置策略的完整草案。策略仍需要由 `agentpolicy` 编译器解析并在任务开始时固定快照。Schema v2 不允许在 YAML 顶层声明 `allowed_routes`，HTTP 路由由工具目录经 `DeriveAllowedRoutes` 确定性派生。

```yaml
schema_version: 2
policy_id: model-training-v1
domain: model_training
mode: strict_allowlist
title: 模型训练专员能力边界
description: >-
  仅允许读取已发布审核数据集、读取模型与算力节点、预检固定 YOLO 配方、
  提交需要人工确认的训练提案以及读取训练进度。禁止 Shell、任意文件写入、
  任意外部 MCP、直接确认入队、直接发布资产和人工审核操作。

sandbox:
  shell: false
  write_files: false
  read_files: false
  skills: false
  external_mcp: false
  generic_multica_request: false

scope:
  workspace_bound: true
  project_scope: all
  asset_kinds:
    - dataset
    - model

allowed_builtin_tools: []

allowed_custom_tools:
  - server: training
    tools:
      - name: training_list_datasets
        max_calls: 30
      - name: training_get_dataset
        max_calls: 60
      - name: training_list_workers
        max_calls: 20
      - name: training_get_capabilities
        max_calls: 20
      - name: training_preview_recipe
        max_calls: 30
      - name: training_list_jobs
        max_calls: 40
      - name: training_get_job
        max_calls: 80
      - name: training_get_logs
        max_calls: 40
      - name: training_get_metrics
        max_calls: 80
      - name: training_propose_job
        max_calls: 10
      - name: training_propose_cancel
        max_calls: 10
  - server: asset-catalog
    tools:
      - name: asset_search
        max_calls: 30
      - name: asset_get
        max_calls: 60
      - name: asset_list_versions
        max_calls: 30
      - name: asset_get_lineage
        max_calls: 30

state_guards:
  forbid_asset_direct_write: true
  forbid_human_mark_overwrite: true
  forbid_review_actions: true
  allowed_geometry_types:
    - bbox
    - polygon
    - mask
  require_human_confirmations:
    - training_propose_job
    - training_propose_cancel
```

策略实现需要同步完善 `DeriveAllowedRoutes` 和 `AllowsRouteForTask`。`DeriveAllowedRoutes` 只从已授权工具派生 GET 读取路由。`POST /api/daemon/tasks/{taskId}/harness/training` 由 `DaemonAuth` 和 `verifyHarnessCapabilityRun` 组成的 MCP 桥接链路保护，不写入策略 YAML，也不作为工作空间 `mat_` 写路由放行。以下路由必须保持禁止状态。

- `POST /api/workspaces/{workspaceId}/training/jobs/{jobId}/confirm`
- `POST /api/workspaces/{workspaceId}/datasets/{assetId}/versions/{versionId}/training`（请求体 `auto_queue=true`）
- `POST /api/workspaces/{workspaceId}/assets/{assetId}/versions/{versionId}/training-approval`
- 任何直接写入 `asset`、`asset_version`、`asset_file` 的通用路由
- 任何能够上传用户自定义脚本或镜像的路由

策略中的 `external_mcp` 字段必须显式为 `false`。策略编译后仍需要检查工具服务器已经在当前智能体上分配、启用且工具已批准。任务领取时固定策略快照与 revision。每次 MCP 桥接调用都会实时校验策略 revision，运行期策略发生修改时立即 fail-closed 返回 403，吊销旧运行，必须发起新任务。

`server/pkg/agentpolicy/parser.go`、`policy.go` 和 `catalog.go` 必须同步扩展。扩展项包括注册 `PolicyModelTrainingV1` 及 `reservedBuiltinPolicyIDs`，把 `training_propose_job`、`training_propose_cancel` 纳入 `requiredConfirmationTools`，让训练工具触发资产/提案强护栏，加入训练只读工具对应的 `DeriveAllowedRoutes` GET 规则，并为 `AllowsRouteForTask` 保留严格拒绝非 GET 的行为。解析器必须接受 `training_*` 工具的确认要求，不能依赖当前只识别 annotation 工具的硬编码集合。

四层边界固定如下。第一层是代理暴露的 `/mcp/training` Streamable HTTP 服务。第二层是所有工具调用统一转为 `POST /api/daemon/tasks/{taskId}/harness/training`，由 `DaemonAuth` 验证 daemon token 和 Harness claim。第三层是该 Handler 调用 `verifyHarnessCapabilityRun`，校验任务快照、策略修订和真实工具名。第四层是通用工作空间请求上的 `TaskPolicyGuard`，它只拦截 `X-Actor-Source == "task_token"`，按派生路由默认拒绝工作空间非 `GET` 写路由。`/mcp/training` 不直连工作空间写路由。

### 3.2 `/mcp/training` 共享 MCP 套件

服务端在 `mcp-tools` 中新增 `POST /mcp/training`，结构与现有 `/mcp/data-processing` 一致。工具调用必须携带任务 ID、尝试次数、派发时间和任务令牌，由后端根据任务快照恢复工作空间、智能体和项目范围。工具自身不接受调用方传入的工作空间 ID 作为授权依据。

#### 工具清单

| 工具 | 类型 | 中文描述 | 关键输入 | 关键输出 |
| --- | --- | --- | --- | --- |
| `training_list_datasets` | 只读 | 列出当前工作空间内满足训练前置条件的数据集版本 | `project_id`、`class_names`、`task_type`、`cursor`、`limit` | `items[]`，含 `asset_id`、`version_id`、状态、`manifest_digest`、样本数、类别和可训练原因 |
| `training_get_dataset` | 只读 | 读取数据集版本的清单、类别、文件摘要、审核状态和切分信息 | `asset_id`、`version_id` | `dataset`、`files_summary`、`split_summary`、`eligibility`、`blocking_reasons[]` |
| `training_list_workers` | 只读 | 查询已注册 GPU 节点的在线状态、标签、显存和可用槽位 | `labels`、`min_free_memory_bytes`、`gpu_count` | `items[]`，含节点状态、GPU 拓扑摘要、可用卡数、版本和最近心跳 |
| `training_get_capabilities` | 只读 | 返回 V1 支持的 YOLO 规格、任务形态、超参边界和资源要求 | 无 | `frameworks[]`、`models[]`、`hyperparameters`、`limits`、`protocol_version` |
| `training_preview_recipe` | 只读 | 校验训练配方，估算切分、显存、时长和输出体量 | `recipe` | `normalized_recipe`、`warnings[]`、`errors[]`、`estimate` |
| `training_list_jobs` | 只读 | 查询训练提案和作业列表 | `status`、`dataset_version_id`、`cursor`、`limit` | `items[]`，含状态、配方摘要、进度、输出模型和错误 |
| `training_get_job` | 只读 | 查询作业详情、确认记录、节点、产物和失败原因 | `job_id` | `job`、`recipe`、`progress`、`worker`、`outputs`、`error` |
| `training_get_logs` | 只读 | 增量读取训练日志 | `job_id`、`after_seq`、`limit` | `items[]`，含 `seq`、时间、阶段、脱敏文本，`next_seq` |
| `training_get_metrics` | 只读 | 增量读取 Loss、mAP 和资源指标 | `job_id`、`after_seq`、`limit` | `items[]`，含 epoch、step、split、name、value、时间，`next_seq` |
| `training_propose_job` | 提案 | 创建需要人工确认的 YOLO 训练提案 | `recipe`、`title`、`issue_id`、`chat_session_id`、`operation_id` | `job`，初始 `status='proposed'`，含预计资源、风险和确认卡数据 |
| `training_propose_cancel` | 提案 | 创建作业取消提案，避免智能体未经确认中断算力 | `job_id`、`reason`、`operation_id` | `proposal_id`、`status='proposed'`、当前作业摘要 |

工具公共 JSON Schema 以 5.1 节的 Canonical Recipe JSON Schema 为唯一事实源。实际实现应拆为 Go `ToolDefinition` 结构，并通过 MCP `tools/list` 返回。所有对象使用 `additionalProperties: false`，服务端仍需执行同一套校验。`training_preview_recipe`、`training_propose_job` 和用户态 preflight 必须调用同一个规范化器，不得维护第二套字段定义。

提案工具的外层请求只包含 `recipe`、`title`、`issue_id`、`chat_session_id` 和 `operation_id`。`dataset_version_id` 位于 Canonical Recipe 内，`epochs`、`batch`、`imgsz`、`seed` 等训练参数只位于 `recipe.hyperparameters`，资源参数只位于 `recipe.resources`。具体 JSON Schema 见 5.1 节。

#### 与 `/mcp/assets` 的组合方式

- 先调用 `asset_search`，按 `kind='dataset'`、`publication='published'`、`verification='verified'`、`review='approved'` 和 `format` 筛选候选。
- 再调用 `asset_get` 读取版本状态、清单摘要和 `metadata.classes`。训练工具会再次做服务端校验，不能把 MCP 返回值当作授权凭据。
- 需要追溯来源时调用 `asset_get_lineage`，确认增强、合并或标注发布的来源版本。
- 训练完成后调用 `training_get_job` 和 `asset_get` 读取模型版本。模型文件不通过 MCP 下载，Worker 使用作业短令牌从控制面流式取数。
- 所有工具名连同 MCP 前缀必须通过 `agentpolicy.HarnessMCPToolName` 计算并校验长度。真实格式为 `mcp__custom_training_<id8>__<tool>`，不能使用 `mcp__training__<tool>`。测试必须覆盖长度、非法字符归一化和同名冲突哈希。

#### `23000` 端点提醒

远程 GPU 节点的 `PLATFORM_BASE_URL` 必须指向主平台宿主机的代理入口 `http://<platform-host>:23000`。MCP 调试和工具调用的规范 URL 是 `http://<platform-host>:23000/mcp/training`。Worker 和 MCP 调试请求不能直接假定 `backend:8080` 或 `mcp-tools:8090` 对局域网可达。代理将 `/mcp/` 转发到 MCP 服务，将 `/api/` 转发到 backend。

工作空间首次启用 `model-training-v1` 前，管理员必须先注册名为 `training` 的 HTTP MCP 服务和 YAML 中引用的 `asset-catalog` 服务，完成 `tools/list` 发现，并在 Workspace MCP 设置中对每个已授权工具保存 schema pin。内置 `/mcp/training` 运行时与工作空间自定义 MCP 的连接凭据分开管理。未完成注册或 pin 时，策略绑定应返回 `unpinned_custom_tool` 和引导信息，不能假定模板绑定成功。推荐训练服务名固定为 `training`，长度不超过 8 个字符。`CustomMCPServerKey` 生成 `custom_training_<id8>`，再由 `HarnessMCPToolName` 生成 `mcp__custom_training_<id8>__<tool>`。

11 个工具在服务名为 `training` 且 ID 为 8 位时的完整名称长度如下。`training_list_datasets` 53、`training_get_dataset` 51、`training_list_workers` 52、`training_get_capabilities` 56、`training_preview_recipe` 54、`training_list_jobs` 49、`training_get_job` 47、`training_get_logs` 48、`training_get_metrics` 51、`training_propose_job` 51、`training_propose_cancel` 54。CI 必须以 `len(HarnessMCPToolName(...)) <= 64` 逐项断言。若注册名或工具名导致超过 64 字符，`HarnessMCPToolName` 按当前实现保留规范化前缀并追加 12 位 SHA-256 截断哈希，测试同时断言哈希稳定且无同名碰撞。

### 3.3 与数据与标注智能体的工单协同

- 数据与标注智能体负责导入、标注、审核和发布数据集。训练智能体只消费 `approved` 的不可变版本。
- 训练智能体可以在当前工单发表评论，说明数据集、类别覆盖、配方、预计资源和提案 ID。它不能把工单直接改成完成，也不能确认自己的提案。
- 人类确认训练提案后，后端在同一事务中记录 `confirmed_by`、`confirmed_at` 和确认时的配方摘要，再将作业入队。
- 训练成功后，后端在原工单和关联训练作业中发布模型链接、主要评估指标、训练报告和 ONNX 验证结果。
- 低于提案阈值的 `mAP50_95`、类别漏检、导出失败、数据分布异常和推理失败项生成“难例回流”建议。建议仍是数据与标注流程的提案，需要人工决定是否新增标注任务。
- 新的训练作业必须引用同一个 `operation_id`，避免智能体重试导致多个占卡作业。

---

## 4. 控制面数据库设计

### 4.1 已核对的数据库基线

- 当前最大迁移号是 **699**，最后四个迁移是 `696`–`699` 的 `dataset_processing_job` 索引。
- `asset_version.review_status` 的硬约束是 `unknown`、`pending`、`approved`、`rejected`。
- `asset_version.publication_status` 只有 `draft` 和 `published`，`verification_status` 只有 `pending`、`verified`、`failed`。
- `asset_relation.kind` 只有 `derived_from`、`fine_tuned_from`、`converted_from`。
- `dataset_processing_job` 已采用提案、队列、运行、成功、失败、取消和 dismiss 状态，并以独立 `CREATE INDEX CONCURRENTLY` 文件建立索引。
- `asset_training_run` 已存在，状态为 `queued`、`preparing`、`running`、`collecting`、`cancelling`、`succeeded`、`failed`、`cancelled`。本方案不替换它。

### 4.2 远程训练服务与旧协议边界

training_job 是独立的一等远程训练服务实体。V1 的服务实现命名为 TrainingService，内部使用 Pull Worker 调度状态机，负责提案、人工确认、队列、Claim、Lease、Heartbeat、日志、指标、取消和产物验收。它不调用 AssetTrainingService.reconcileTraining，不依赖 trainingexec.Executor 的 ensure/status/cancel 轮询协议，也不把远程 Worker 适配成旧服务的本地执行器。

既有 AssetTrainingService、asset_training_run、asset_training_approval 和 trainingexec.Executor 继续共存，服务既有本地训练 API。它们的本地盘根目录、单输入最多 1000 文件、15 秒 reconcile、控制面物化输入和本地 outputs 收集约束不适用于 V1 training_job。V1 不伪造 asset_training_approval，不调用带有该硬门禁的 AssetTrainingService.Submit，也不创建 asset_training_run 作为远程调度前置条件。

V1 复用的底层资产原语固定为 asset、asset_version、asset_file、asset_object_receipt、asset_relation、asset_audit、asset_evaluation 和 assetstore.Store。资产文件、对象收据和最终 manifest 仍由 AssetService 的事务校验规则约束，TrainingService 不直接读取未登记路径。

训练准入必须同时满足 publication_status='published'、verification_status='verified'、review_status='approved'、manifest_digest 完整且所有文件收据有效，并且 D4 人类显式确认入队。旧 asset_training_approval 是另一套显式训练授权记录，与 V1 共存但互不转换。V1 不写伪造 approval 行，也不把旧 Submit 的授权检查当作远程训练门禁。该边界在所有者决定是否让两套授权在未来合并前保持固定。

评估记录选择复用 asset_evaluation。按当前源码的 637_asset_training.up.sql，training_run_id、dataset_manifest、code_sha256、environment_sha256、context_digest 以及模型和数据集版本列均为 NOT NULL，training_run_id 没有外键，也没有要求存在 asset_training_run 行。645_evaluation_run.up.sql 的 UNIQUE (workspace_id, training_run_id) 约束要求每个作业最多写一条主评估记录。split.test > 0 时主记录写入 split='test'，split.test == 0 时主记录写入 split='val'，val 和 test 的全部细项仍放入 metrics JSON。当前 637 文件未声明这些摘要列的正则 CHECK，V1 在 TrainingService 和发布事务中强制它们为小写 64 位 SHA-256，并把该校验作为后续 schema hardening 的迁移验收项。model_version_id、dataset_version_id 和 training_run_id 都使用 UUID。这个方案与现有 NOT NULL、无外键和唯一键约束均不冲突。

### 4.3 迁移编号序列与文件成对规则

当前最大迁移号是 699。V1 新增迁移固定使用 700 至 729，每个数字只出现一次。表迁移和索引迁移都必须有同号的 .up.sql 与 .down.sql。每个包含 CREATE INDEX CONCURRENTLY 或 CREATE UNIQUE INDEX CONCURRENTLY 的 .up.sql 只包含一条 CREATE 语句，对应 .down.sql 只包含匹配的 DROP INDEX CONCURRENTLY 语句。表迁移的 .down.sql 负责删除本迁移创建的表，不使用外键和级联。

| 迁移号 | .up.sql 与职责 | .down.sql |
| --- | --- | --- |
| 700 | 700_training_worker.up.sql，创建 training_worker | 700_training_worker.down.sql |
| 701 | 701_training_worker_id_idx.up.sql，training_worker.id 唯一索引 | 701_training_worker_id_idx.down.sql |
| 702 | 702_training_worker_token_idx.up.sql，training_worker.token_hash 唯一索引 | 702_training_worker_token_idx.down.sql |
| 703 | 703_training_worker_workspace_state_idx.up.sql，节点列表和心跳索引 | 703_training_worker_workspace_state_idx.down.sql |
| 704 | 704_training_job.up.sql，创建含远程租约字段的 training_job | 704_training_job.down.sql |
| 705 | 705_training_job_id_idx.up.sql，training_job.id 唯一索引 | 705_training_job_id_idx.down.sql |
| 706 | 706_training_job_operation_idx.up.sql，workspace_id 与 operation_id 幂等索引 | 706_training_job_operation_idx.down.sql |
| 707 | 707_training_job_queue_idx.up.sql，队列 Claim 索引 | 707_training_job_queue_idx.down.sql |
| 708 | 708_training_job_worker_lease_idx.up.sql，节点租约索引 | 708_training_job_worker_lease_idx.down.sql |
| 709 | 709_training_job_project_status_idx.up.sql，项目和状态查询索引 | 709_training_job_project_status_idx.down.sql |
| 710 | 710_training_job_metric.up.sql，创建 training_job_metric | 710_training_job_metric.down.sql |
| 711 | 711_training_job_metric_id_idx.up.sql，training_job_metric.id 唯一索引 | 711_training_job_metric_id_idx.down.sql |
| 712 | 712_training_job_metric_sequence_idx.up.sql，作业指标序列幂等索引 | 712_training_job_metric_sequence_idx.down.sql |
| 713 | 713_training_job_metric_query_idx.up.sql，指标增量查询索引 | 713_training_job_metric_query_idx.down.sql |
| 714 | 714_training_job_workspace_created_idx.up.sql，工作空间作业列表索引 | 714_training_job_workspace_created_idx.down.sql |
| 715 | 715_training_job_log.up.sql，创建 training_job_log | 715_training_job_log.down.sql |
| 716 | 716_training_job_log_id_idx.up.sql，training_job_log.id 唯一索引 | 716_training_job_log_id_idx.down.sql |
| 717 | 717_training_job_log_sequence_idx.up.sql，作业日志序列幂等索引 | 717_training_job_log_sequence_idx.down.sql |
| 718 | 718_training_job_log_query_idx.up.sql，日志增量查询索引 | 718_training_job_log_query_idx.down.sql |
| 719 | 719_training_cancel_proposal.up.sql，创建取消提案表 | 719_training_cancel_proposal.down.sql |
| 720 | 720_training_cancel_proposal_id_idx.up.sql，取消提案主键唯一索引 | 720_training_cancel_proposal_id_idx.down.sql |
| 721 | 721_training_cancel_proposal_job_state_idx.up.sql，取消提案作业状态索引 | 721_training_cancel_proposal_job_state_idx.down.sql |
| 722 | 722_training_artifact_upload.up.sql，创建产物上传会话表 | 722_training_artifact_upload.down.sql |
| 723 | 723_training_artifact_upload_id_idx.up.sql，上传会话主键唯一索引 | 723_training_artifact_upload_id_idx.down.sql |
| 724 | 724_training_artifact_upload_part.up.sql，创建产物分片表 | 724_training_artifact_upload_part.down.sql |
| 725 | 725_training_artifact_upload_part_id_idx.up.sql，分片主键唯一索引 | 725_training_artifact_upload_part_id_idx.down.sql |
| 726 | 726_training_artifact_upload_part_lookup_idx.up.sql，training_artifact_upload_part 唯一查重索引 | 726_training_artifact_upload_part_lookup_idx.down.sql |
| 727 | 727_training_job_execution_token_due_idx.up.sql，作业短令牌过期扫描索引 | 727_training_job_execution_token_due_idx.down.sql |
| 728 | 728_training_artifact_upload_job_path_idx.up.sql，上传会话作业路径唯一幂等索引 | 728_training_artifact_upload_job_path_idx.down.sql |
| 729 | 729_training_artifact_upload_expiry_idx.up.sql，上传会话状态过期清理索引 | 729_training_artifact_upload_expiry_idx.down.sql |

server/cmd/migrate/main.go 的 concurrentIndexCleanups 仅登记全部 `.up.sql` 中并发建索引迁移的精确映射。所有 `.down.sql` 均只执行 `DROP INDEX CONCURRENTLY IF EXISTS`，不含并发建索引语句，严禁登记到 `concurrentDownIndexCleanups`。go test ./cmd/migrate/... 和 go test ./internal/migrations/... 以此为验收依据。

| version | indexName |
| --- | --- |
| 701_training_worker_id_idx | training_worker_id_idx |
| 702_training_worker_token_idx | training_worker_token_idx |
| 703_training_worker_workspace_state_idx | training_worker_workspace_state_idx |
| 705_training_job_id_idx | training_job_id_idx |
| 706_training_job_operation_idx | training_job_operation_idx |
| 707_training_job_queue_idx | training_job_queue_idx |
| 708_training_job_worker_lease_idx | training_job_worker_lease_idx |
| 709_training_job_project_status_idx | training_job_project_status_idx |
| 711_training_job_metric_id_idx | training_job_metric_id_idx |
| 712_training_job_metric_sequence_idx | training_job_metric_sequence_idx |
| 713_training_job_metric_query_idx | training_job_metric_query_idx |
| 714_training_job_workspace_created_idx | training_job_workspace_created_idx |
| 716_training_job_log_id_idx | training_job_log_id_idx |
| 717_training_job_log_sequence_idx | training_job_log_sequence_idx |
| 718_training_job_log_query_idx | training_job_log_query_idx |
| 720_training_cancel_proposal_id_idx | training_cancel_proposal_id_idx |
| 721_training_cancel_proposal_job_state_idx | training_cancel_proposal_job_state_idx |
| 723_training_artifact_upload_id_idx | training_artifact_upload_id_idx |
| 725_training_artifact_upload_part_id_idx | training_artifact_upload_part_id_idx |
| 726_training_artifact_upload_part_lookup_idx | training_artifact_upload_part_lookup_idx |
| 727_training_job_execution_token_due_idx | training_job_execution_token_due_idx |
| 728_training_artifact_upload_job_path_idx | training_artifact_upload_job_path_idx |
| 729_training_artifact_upload_expiry_idx | training_artifact_upload_expiry_idx |

本序列中不存在第二个 714，短令牌过期索引统一使用 727_training_job_execution_token_due_idx 文件名。

### 4.4 training_worker DDL 草案

    CREATE TABLE IF NOT EXISTS training_worker (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        node_name TEXT NOT NULL CHECK (length(node_name) BETWEEN 1 AND 120),
        hostname TEXT NOT NULL DEFAULT '',
        state TEXT NOT NULL DEFAULT 'pending'
            CHECK (state IN ('pending', 'active', 'draining', 'offline', 'revoked')),
        token_hash TEXT NOT NULL CHECK (token_hash ~ '^[a-f0-9]{64}$'),
        token_prefix TEXT NOT NULL DEFAULT '' CHECK (length(token_prefix) BETWEEN 0 AND 16),
        token_generation INTEGER NOT NULL DEFAULT 1 CHECK (token_generation > 0),
        protocol_version INTEGER NOT NULL DEFAULT 1 CHECK (protocol_version = 1),
        worker_version TEXT NOT NULL DEFAULT '',
        labels JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(labels) = 'object'),
        hardware JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(hardware) = 'object'),
        gpu_count INTEGER NOT NULL DEFAULT 0 CHECK (gpu_count BETWEEN 0 AND 16),
        max_parallel_jobs INTEGER NOT NULL DEFAULT 1 CHECK (max_parallel_jobs BETWEEN 1 AND 16),
        last_heartbeat_at TIMESTAMPTZ,
        last_claim_at TIMESTAMPTZ,
        registered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        revoked_at TIMESTAMPTZ
    );

### 4.5 training_job、日志和 GPU 槽位字段

    CREATE TABLE IF NOT EXISTS training_job (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        project_id UUID,
        asset_training_run_id UUID,
        version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
        attempt_count INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
        max_attempts INTEGER NOT NULL DEFAULT 2 CHECK (max_attempts BETWEEN 1 AND 10),
        operation_id TEXT NOT NULL DEFAULT '' CHECK (length(operation_id) <= 128),
        status TEXT NOT NULL DEFAULT 'proposed'
            CHECK (status IN ('proposed', 'queued', 'claimed', 'preparing', 'running',
                              'uploading', 'succeeded', 'failed', 'cancelling', 'cancelled')),
        priority INTEGER NOT NULL DEFAULT 50 CHECK (priority BETWEEN 0 AND 100),
        auto_queue BOOLEAN NOT NULL DEFAULT false,
        title TEXT NOT NULL DEFAULT '' CHECK (length(title) <= 200),
        recipe JSONB NOT NULL CHECK (jsonb_typeof(recipe) = 'object'),
        recipe_digest TEXT NOT NULL CHECK (recipe_digest ~ '^[a-f0-9]{64}$'),
        dataset_asset_id UUID NOT NULL,
        dataset_version_id UUID NOT NULL,
        dataset_manifest_digest TEXT NOT NULL CHECK (dataset_manifest_digest ~ '^[a-f0-9]{64}$'),
        base_model_asset_id UUID,
        base_model_version_id UUID,
        output_asset_id UUID,
        output_version_id UUID,
        created_by UUID NOT NULL,
        created_by_type TEXT NOT NULL CHECK (created_by_type IN ('member', 'agent')),
        chat_session_id UUID,
        issue_id UUID,
        confirmed_by UUID,
        confirmed_at TIMESTAMPTZ,
        worker_id UUID,
        claim_token UUID,
        lease_until TIMESTAMPTZ,
        execution_token_hash TEXT NOT NULL DEFAULT ''
            CHECK (execution_token_hash = '' OR execution_token_hash ~ '^[a-f0-9]{64}$'),
        execution_token_expires_at TIMESTAMPTZ,
        allocated_gpu_indices INT[] NOT NULL DEFAULT '{}'::int[],
        allocated_gpu_uuids TEXT[] NOT NULL DEFAULT '{}'::text[],
        progress_current INTEGER NOT NULL DEFAULT 0 CHECK (progress_current >= 0),
        progress_total INTEGER NOT NULL DEFAULT 0 CHECK (progress_total >= 0),
        progress_stage TEXT NOT NULL DEFAULT '',
        current_epoch INTEGER NOT NULL DEFAULT 0 CHECK (current_epoch >= 0),
        total_epochs INTEGER NOT NULL DEFAULT 0 CHECK (total_epochs >= 0),
        last_metric_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_metric_seq >= 0),
        last_log_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_log_seq >= 0),
        result JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(result) = 'object'),
        error_code TEXT NOT NULL DEFAULT '',
        error_message TEXT NOT NULL DEFAULT '',
        cancel_reason TEXT NOT NULL DEFAULT '',
        cancel_requested_at TIMESTAMPTZ,
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        started_at TIMESTAMPTZ,
        finished_at TIMESTAMPTZ
    );

allocated_gpu_indices 和 allocated_gpu_uuids 是 Claim 的持久化事实源。Claim 事务先对目标 training_worker 行执行 FOR UPDATE，再锁定一个 queued 作业。事务读取 hardware.gpus 的 ordered_indices 和 UUID，减去该节点所有活动作业的两组 allocated 数组，按 ordered_indices 扫描连续区间，校验每张卡的显存和 p2p_matrix。找到区间后同一事务同时写入两组数组、worker_id、claim_token、lease_until 和 execution_token。没有连续区间时保持 queued。释放、取消确认、租约回收和终态清理都在锁定作业后把两组数组恢复为空数组。GPU UUID 与索引数量必须相等，重复或不在硬件快照中的值直接拒绝。

asset_training_run_id 仅保留与旧本地训练协议的可选关联字段，V1 TrainingService 创建的 training_job 保持 NULL。V1 的作业状态、日志、指标、取消提案、GPU 占用和产物上传均以 training_job 及本节新增表为事实源。

training_job_log 用于 Worker 日志上报、REST 增量读取和 training_get_logs MCP 工具。

    CREATE TABLE IF NOT EXISTS training_job_log (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        job_id UUID NOT NULL,
        sequence BIGINT NOT NULL CHECK (sequence > 0),
        level TEXT NOT NULL DEFAULT 'info' CHECK (level IN ('debug', 'info', 'warn', 'error')),
        stage TEXT NOT NULL DEFAULT '',
        message TEXT NOT NULL CHECK (length(message) BETWEEN 1 AND 32768),
        metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
        recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
    );

日志先脱敏后落库。默认保留 30 天，终态作业超过保留期只保留首尾摘要和序列游标。GET logs 与 training_get_logs 使用 after_seq、limit 和 next_seq，清理任务只删除日志表记录，不影响 training_job。

### 4.6 指标、取消提案和产物上传持久化

training_job_metric.id 建立独立唯一并发索引，(job_id, sequence, metric_name) 建立幂等唯一索引。重复上报只返回已有记录。

    CREATE TABLE IF NOT EXISTS training_job_metric (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        job_id UUID NOT NULL,
        sequence BIGINT NOT NULL CHECK (sequence > 0),
        epoch INTEGER NOT NULL DEFAULT 0 CHECK (epoch >= 0),
        step INTEGER NOT NULL DEFAULT 0 CHECK (step >= 0),
        split TEXT NOT NULL DEFAULT '' CHECK (split IN ('', 'train', 'val', 'test', 'system')),
        metric_name TEXT NOT NULL CHECK (length(metric_name) BETWEEN 1 AND 120),
        metric_value DOUBLE PRECISION NOT NULL,
        unit TEXT NOT NULL DEFAULT '',
        payload JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
        recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
    );

    CREATE TABLE IF NOT EXISTS training_cancel_proposal (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        job_id UUID NOT NULL,
        version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
        status TEXT NOT NULL DEFAULT 'proposed'
            CHECK (status IN ('proposed', 'confirmed', 'rejected')),
        reason TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000),
        proposed_by UUID NOT NULL,
        proposed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        confirmed_by UUID,
        confirmed_at TIMESTAMPTZ,
        rejected_by UUID,
        rejected_at TIMESTAMPTZ,
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
    );

training_propose_cancel 只创建 proposed 行。人类确认接口带 proposal.version，在同一事务中把提案置为 confirmed、把仍在执行的 training_job 置为 cancelling，并写 cancel_requested_at。人类驳回接口把提案置为 rejected，作业保持原状态。重复确认或驳回返回版本冲突，不会重复发送终止信号。

现有 asset_upload_session 要求 asset_id、version_id、file_id 均为 NOT NULL，无法在报告验收前承载尚未创建资产的产物。V1 选择新增 training_artifact_upload 和 training_artifact_upload_part，不伪造 asset_upload_session 的草稿关联。

    CREATE TABLE IF NOT EXISTS training_artifact_upload (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        job_id UUID NOT NULL,
        file_id UUID NOT NULL,
        relative_path TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 512),
        role TEXT NOT NULL CHECK (length(role) BETWEEN 1 AND 100),
        store_id TEXT NOT NULL,
        object_key TEXT NOT NULL,
        expected_size BIGINT NOT NULL CHECK (expected_size >= 0),
        expected_sha256 TEXT NOT NULL CHECK (expected_sha256 ~ '^[a-f0-9]{64}$'),
        part_size BIGINT NOT NULL CHECK (part_size BETWEEN 5242880 AND 67108864),
        part_count INTEGER NOT NULL CHECK (part_count BETWEEN 1 AND 10000),
        state TEXT NOT NULL DEFAULT 'initializing'
            CHECK (state IN ('initializing', 'uploading', 'sealing', 'complete', 'cancelled', 'expired')),
        backend_upload_id TEXT NOT NULL DEFAULT '',
        expires_at TIMESTAMPTZ NOT NULL,
        created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
        completed_at TIMESTAMPTZ,
        cleaned_at TIMESTAMPTZ
    );

    CREATE TABLE IF NOT EXISTS training_artifact_upload_part (
        id UUID NOT NULL,
        workspace_id UUID NOT NULL,
        upload_id UUID NOT NULL,
        part_number INTEGER NOT NULL CHECK (part_number BETWEEN 1 AND 10000),
        size_bytes BIGINT NOT NULL CHECK (size_bytes BETWEEN 0 AND 67108864),
        sha256 TEXT NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
        etag TEXT NOT NULL DEFAULT '',
        state TEXT NOT NULL CHECK (state IN ('writing', 'complete')),
        updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
    );

分片接收端用 upload_id、part_number 和 sha256 幂等。报告、所有分片和整体摘要通过后，TrainingService 在事务中创建 draft asset、draft asset_version、asset_file 和 asset_object_receipt，再执行发布校验。失败或过期会话标记 cancelled/expired，并为 store_id、object_key 创建 asset_cleanup_intent。清理 Worker 在宽限期后删除未被 receipt 引用的对象并标记 cleaned_at。

### 4.7 并发索引语句与清理登记

每个索引迁移正文只放一条语句。以 711 为例，其他索引按 4.3 表中的名称逐一生成对应 up/down 文件。

    -- 711_training_job_metric_id_idx.up.sql
    CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_job_metric_id_idx
        ON training_job_metric (id);

    -- 711_training_job_metric_id_idx.down.sql
    DROP INDEX CONCURRENTLY IF EXISTS training_job_metric_id_idx;

    -- 726_training_artifact_upload_part_lookup_idx.up.sql
    CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_part_lookup_idx
        ON training_artifact_upload_part (upload_id, part_number);

    -- 728_training_artifact_upload_job_path_idx.up.sql
    CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_job_path_idx
        ON training_artifact_upload (workspace_id, job_id, relative_path);

    -- 729_training_artifact_upload_expiry_idx.up.sql
    CREATE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_expiry_idx
        ON training_artifact_upload (state, expires_at);

实现 M1 时必须把 4.3 的完整登记表同步到 server/cmd/migrate/main.go 的 concurrentIndexCleanups。迁移测试扫描每个 700–729 的文件名数字前缀，确认没有重名、没有缺失配对、没有并发索引未登记和没有表迁移混入 CREATE INDEX CONCURRENTLY。任何 down 文件都不得登记到 concurrentDownIndexCleanups，因为本序列的 down 文件只执行 DROP INDEX CONCURRENTLY IF EXISTS。

### 4.8 状态机、租约、幂等与取消

    proposed --human confirm/auto_queue--> queued --worker claim--> claimed
       |                                      |                     |
   +--human dismiss----------------------> cancelled             v
                                          preparing --start------> running
                                              |                      |
                                              +--cancel request----> cancelling
                                                                     |       |
                                          uploading <----------------+       |
                                              |                              |
                                              succeeded <--------------------+
                                              failed  <--terminal error-----+
                                              cancelled <-- SIGTERM/SIGKILL then /complete status=cancelled

状态迁移表固定使用 (from_status, action, actor_role, to_status)。

| from_status | action | actor_role | to_status |
| --- | --- | --- | --- |
| proposed | confirm | member/owner/admin | queued |
| proposed | auto_queue | human member/owner/admin | queued |
| proposed | dismiss | human member/owner/admin | cancelled |
| queued | claim | training_worker | claimed |
| queued | cancel_request | human/admin | cancelled |
| claimed | prepare | training_worker | preparing |
| preparing | start | training_worker | running |
| running | upload_begin | training_worker | uploading |
| uploading | complete_success | training_worker/control_plane | succeeded |
| claimed/preparing/running/uploading | cancel_request | human/admin/control_plane | cancelling |
| cancelling | complete_cancelled | training_worker | cancelled |
| claimed/preparing/running/uploading | terminal_error | training_worker/control_plane | failed |
| claimed/preparing/running/uploading | lease_expired_requeue | control_plane | queued |
| claimed/preparing/running/uploading | lease_expired_exhausted | control_plane | failed |
| cancelling | lease_expired_force_cancel | control_plane | cancelled |

proposed 到 queued 只能由人类确认接口或人类请求携带的 auto_queue=true 执行。智能体 training_propose_job 永远停在 proposed。queued 作业收到人类取消请求时直接转 cancelled。dismiss 统一写入 cancelled，DDL CHECK、Zod enum、REST 描述和前端状态显示全部使用 cancelled，不引入 dismissed。租约在 claimed、preparing、running 或 uploading 过期时按重试预算 requeue 或 failed。cancelling 超时执行 lease_expired_force_cancel，控制面把失联节点标为 offline 或 draining，释放 GPU 槽位并将作业置为 cancelled。

工作空间删除由 `server/pkg/db/queries/workspace.sql` 显式编排七张新训练表的清理。流程先取消 training_job 的活跃状态并吊销 training_worker 节点令牌，再扫描 training_artifact_upload 中未被 asset_object_receipt 引用的对象，为每个对象登记 asset_cleanup_intent，随后删除终态 training_job、training_job_metric、training_job_log、training_cancel_proposal、training_artifact_upload_part、training_artifact_upload 和 training_worker 记录。清理顺序不依赖外键或级联，cleanup intent 必须保留到对象删除完成。

Claim 使用事务和 FOR UPDATE SKIP LOCKED。默认租约 60 秒，Worker 每 20 秒续租。成功的 POST /api/training-workers/v1/jobs/{jobId}/lease 必须在同一条件更新中顺延 lease_until 和 execution_token_expires_at。当前 execution token 的新过期时间取 max(当前过期时间, now()+15 分钟)，保证长训练和大产物分片上传不断链。

所有涉及 claim_token 的上报在过期或不匹配时返回 HTTP 409 和 error_code=lease_lost。旧 Worker 收到后立即停止本地训练容器，执行 SIGTERM、30 秒等待、SIGKILL，删除容器并释放 GPU 数组。控制面不会接受旧 Worker 的迟到日志、指标、产物或终态更新。attempt_count 在租约回收时递增，达到 max_attempts 才转 failed。

/api/training-workers/v1/jobs/{jobId}/complete 是唯一终态入口，接受 status=succeeded、status=failed 或 status=cancelled。cancelled 只有在 Worker 已停止容器并释放槽位后才可确认，并承载取消确认语义。训练结果、失败原因和取消确认写入 result/error 字段，重复终态请求按 version 幂等。

---

## 5. 训练配方与模型资产发布契约

### 5.1 唯一 Canonical Recipe JSON Schema

3.2 节和本节共用一份 Canonical Recipe。MCP tools/list、training_preview_recipe、training_propose_job、用户态 preflight、确认接口和 Worker claim 快照都引用同一份 schema。recipe 外层不再放 epochs、batch、imgsz、seed 等训练字段，hyperparameters 不允许空 properties 配合 additionalProperties=false 的死锁结构。

```json
{
      "type": "object",
      "additionalProperties": false,
      "required": [
        "framework",
        "task_type",
        "model_spec",
        "dataset_version_id",
        "split",
        "hyperparameters",
        "resources"
      ],
      "properties": {
        "framework": {"const": "ultralytics"},
        "task_type": {"enum": ["yolo_detect", "yolo_seg"]},
        "model_spec": {"enum": ["yolo11n", "yolo11s", "yolo11m", "yolo11l", "yolov8n", "yolov8s", "yolov8m", "yolov8l"]},
        "pretrained": {"type": "boolean", "default": true},
        "pretrained_digest": {"type": "string", "pattern": "^[a-f0-9]{64}$"},
        "dataset_version_id": {"type": "string", "format": "uuid"},
        "base_model_version_id": {"type": ["string", "null"], "format": "uuid"},
        "split": {
          "type": "object",
          "additionalProperties": false,
          "required": ["train", "val", "test", "seed"],
          "properties": {
            "train": {"type": "number", "exclusiveMinimum": 0, "maximum": 1},
            "val": {"type": "number", "exclusiveMinimum": 0, "maximum": 1},
            "test": {"type": "number", "minimum": 0, "maximum": 1},
            "seed": {"type": "integer", "minimum": 0, "maximum": 2147483647}
          }
        },
        "hyperparameters": {
          "type": "object",
          "additionalProperties": false,
          "required": ["epochs", "batch", "imgsz", "optimizer", "seed"],
          "properties": {
            "epochs": {"type": "integer", "minimum": 1, "maximum": 300},
            "batch": {"type": "integer", "minimum": 1, "maximum": 256},
            "imgsz": {"type": "integer", "enum": [320, 416, 512, 640, 960, 1280]},
            "optimizer": {"enum": ["auto", "SGD", "Adam", "AdamW"]},
            "lr0": {"type": "number", "minimum": 0.000001, "maximum": 1},
            "lrf": {"type": "number", "minimum": 0.001, "maximum": 1},
            "momentum": {"type": "number", "minimum": 0.6, "maximum": 0.99},
            "weight_decay": {"type": "number", "minimum": 0, "maximum": 0.1},
            "warmup_epochs": {"type": "integer", "minimum": 0, "maximum": 10},
            "patience": {"type": "integer", "minimum": 0, "maximum": 100},
            "workers": {"type": "integer", "minimum": 0, "maximum": 16},
            "seed": {"type": "integer", "minimum": 0, "maximum": 2147483647},
            "amp": {"type": "boolean"},
            "cache": {"enum": [false, "disk"]},
            "freeze": {"type": "integer", "minimum": 0, "maximum": 20},
            "dropout": {"type": "number", "minimum": 0, "maximum": 0.5}
          }
        },
        "resources": {
          "type": "object",
          "additionalProperties": false,
          "required": ["gpu_count", "timeout_seconds"],
          "properties": {
            "gpu_count": {"type": "integer", "minimum": 1, "maximum": 8},
            "node_selector": {"type": "object", "additionalProperties": {"type": "string"}},
            "timeout_seconds": {"type": "integer", "minimum": 60, "maximum": 604800}
          }
        }
      }
}
```

split.train + split.val + split.test 必须等于 1，seed 只以 split.seed 作为切分事实源。hyperparameters.seed 与 split.seed 必须相同，或者规范化器拒绝请求。服务端补齐可选默认值后再计算 recipe_digest，Worker 只接受规范化后的 JSON。未知字段拒绝，任何字段都不透传到 Ultralytics、Shell 或 Docker。

支持的任务形态和模型规格如下。

| task_type | 训练输入 | 产物 | V1 支持规格 |
| --- | --- | --- | --- |
| yolo_detect | COCO 或已导出的 YOLO 检测数据集 | 检测 ONNX、检测指标、框可视化 | yolo11n/s/m/l、yolov8n/s/m/l |
| yolo_seg | COCO 多边形或掩码，或已导出的 YOLO-Seg 数据集 | 分割 ONNX、框和掩码指标、轮廓可视化 | yolo11n/s/m/l、yolov8n/s/m/l |

### 5.2 与现有数据处理导出契约衔接

训练输入优先复用现有数据与标注闭环生成的受管数据集版本，不把训练容器当作数据格式转换器。控制面在生成输入清单时按下面顺序处理。

1. 如果源版本已经包含稳定的 YOLO 目录和 `data.yaml`，只校验文件角色、类别顺序、图像清单和摘要，然后直接分发。
2. 如果源版本只有经审核发布的 COCO 文件，复用 `server/pkg/annotation` 的导出契约生成训练暂存目录。检测标签使用 `WriteYOLODetectionLabel` 的 `cls cx cy w h` 六位小数格式，分割标签使用 `WriteYOLOSegLabel` 的 `cls x1 y1 x2 y2 ...` 归一化轮廓格式，负样本保留空标签文件。
3. COCO 来源中的 `bbox`、`polygon`、COCO RLE 和外部 PNG 掩码按照现有 `annotation` 包规则转换。无法生成至少三个有效轮廓点时记录警告并按既有契约回退到 bbox 轮廓，训练报告必须统计回退数量。
4. 不直接复用 `server/pkg/annotation/export_yolo.go` 中硬编码 `train: images`、`val: images` 的 `WriteYOLODataYAML`。新增 `WriteYOLOSplitDataYAML`，它只接受控制面生成的独立 train、val、test 相对路径或清单文件，写出三套不重叠路径和稳定类别序号。类别序号来自审核版本，不允许训练容器重新排序。
5. 数据处理服务已有的 `publishDatasetVersion`、对象收据、`RefreshAssetManifest` 和零拷贝复用流程继续负责数据集版本发布。训练服务只读取已经发布的版本，不能绕过这些流程直接访问未登记文件。
6. 训练暂存目录的生成摘要写入 `split_manifest.json` 和 `TRAINING_REPORT.json`。同一数据集版本、同一配方和同一切分种子必须得到相同的输入清单摘要。

因此，`dataset_processing_job` 仍负责合并、增强、抽帧、清洗和模型预标注。训练调度使用独立的 `training_job`，但共享资产文件、对象收据、清单摘要和发布事务。

### 5.3 数据切分策略

1. 如果源版本已经包含稳定的 `train`、`val`、`test` 清单，优先复用清单。清单文件和切分摘要参与 `dataset_manifest_digest`。
2. 如果只有已审核 COCO，控制面依据 Canonical Recipe 的 `split.seed` 和图片 SHA-256 对样本排序，再执行比例切分。相同源图和其增强派生图必须保持在同一切分，避免泄漏。
3. 小于 10 张图片的数据集拒绝自动切分，要求人工先补齐数据或在 UI 中明确选择已有切分。`val` 和 `test` 为空时不能生成可比较的正式评估。
4. 每个类别都要做分层检查。无法满足每个切分最少一个正样本时，提案显示风险并默认拒绝，只有人类调整数据集后重新提交才能继续。
5. 控制面是切分的唯一事实源。它在不可变原始数据集版本缓存上生成 `split_manifest.json` 和 `data.yaml`，清单逐文件记录 `file_id`、`rel_path`、`split`、`size`、`sha256`，并将两者随作业快照下发。控制面使用 Go 包中的 `WriteYOLOSplitDataYAML` 生成 data.yaml。Worker 只按清单建立只读目录视图或符号链接，校验清单摘要和 data.yaml 摘要后只读挂载使用，不在 Worker 侧重新调用或重新切分。训练报告中的文件顺序、类别序号和切分比例必须来自同一清单。

### 5.4 离线预训练权重缓存

- 平台发布与训练镜像绑定的 `PRETRAINED_WEIGHTS_MANIFEST.json`，每项包含模型规格、版本、相对路径和 SHA-256。
- Worker 的只读权重目录由 `TRAINING_PRETRAINED_DIR` 指向，例如 `/var/lib/aimodel/pretrained`。缓存命中时只允许使用清单中存在且哈希匹配的文件。
- Worker 默认 `TRAINING_ALLOW_NETWORK=false`。缺少权重时作业在 `preparing` 阶段失败，错误码为 `pretrained_weight_unavailable`，不会访问公网下载。
- 生产环境通过离线镜像导入或受控文件分发更新权重。更新前先校验清单，旧权重保留到所有运行中的作业结束，再按镜像和缓存清理规则回收。
- 提案响应明确返回 `pretrained_cache_hit`、权重摘要和需要的磁盘空间，避免节点领取后才发现缺文件。

### 5.5 训练产出物清单

| 相对路径 | `asset_file.role` | 内容与校验 |
| --- | --- | --- |
| `weights/best.pt` | `source_weights` | 原生训练权重，SHA-256，供后续复训审计 |
| `weights/best.onnx` | `weights` | `infer-runner` 首选推理权重，必须能通过 ONNX Runtime 加载 |
| `metadata/labels.json` | `metadata` | 稳定类别序号、类别 ID、显示名和颜色 |
| `metadata/model_metadata.json` | `metadata` | `framework`、`format`、`task_type`、`classes`、`input_size`、训练版本和导出参数 |
| `metrics/metrics.json` | `metrics` | train、val、test 指标和主指标定义 |
| `TRAINING_REPORT.json` | `report` | 配方摘要、输入清单、权重摘要、环境摘要、切分、警告、退出状态和验证结果 |
| `plots/results.png` | `report` | epoch、Loss、mAP 曲线图 |
| `plots/confusion_matrix.png` | `report` | 验证集混淆矩阵，若任务支持 |
| `plots/val_batch0_pred.jpg` | `report` | 验证集预测可视化，数量受上限约束 |

产物目录必须只有声明的普通文件，不得存在符号链接、设备文件、隐藏未声明文件或路径穿越。Worker 在上传前本地生成 `outputs_manifest.json`，控制面再次逐文件核对。

### 5.6 `infer-runner` 兼容性核对表

| 契约项 | 当前基线 | 训练产物要求 | V1 验收 |
| --- | --- | --- | --- |
| 权重路径 | `infer-runner` 从 `weights_object_key` 解析资产对象目录 | `best.onnx` 以 `role='weights'` 登记并生成对象收据 | 只读挂载下 `GET /healthz` 和 `POST /v1/infer-batch` 成功 |
| ONNX 格式 | 当前支持 `.onnx`，优先 CUDAExecutionProvider，失败回退 CPU | 导出固定 opset 和输入布局，禁止依赖训练容器私有路径 | ONNX Runtime CPU 加载成功，输入输出名称固定写入报告 |
| 检测输出 | 当前 `_decode_yolo_onnx` 支持 `[N,6]` 和 `[4+C,N]` | `yolo_detect` 输出必须落入这两个契约之一 | 真实图片产生正确框、类别和分数 |
| 分割输出 | 当前代码只把结果转换成 bbox，尚未完成实例掩码解码 | M2 必须扩展 `infer-runner` 解析双输出 `(pred, proto)`，输出 `geometry='polygon'`，并把 mask-only 标注任务的轮廓转换为受管 mask RLE | `yolo_seg` 真实图片能生成合法多边形或 mask，并能写入 `ai_draft` |
| 类别映射 | 后端从 `metadata.classes` 读取类别，传入 `ModelRef.classes` | `classes` 按 ONNX 类别索引排序，不能只保存显示名映射 | 类别 ID、名称、标注任务标签映射一致 |
| 输入尺寸 | 当前请求默认 640，并优先读取 ONNX 输入形状 | `AssetMetadata.InputSize` 经 `extractModelMetadata` 写入 `inference.ModelRef.InputSize`，并与 ONNX 输入形状一致 | 非 640 模型仍能正确 letterbox 和还原坐标 |
| 文件筛选 | 模型选择器要求已发布、已校验并存在权重，多个文件优先 ONNX | `best.onnx` 的扩展名和 `role='weights'` 同时满足 | 同一版本同时存在 PT 和 ONNX 时选择 ONNX |
| 指标选模 | 优先最新 `asset_evaluation.metrics`，再回退 `metadata.metrics` | `metrics.json` 摘要写进 `metadata.metrics`，评估记录写入 `asset_evaluation` | `mAP50_95`、`mAP50`、`F1` 排序与任务形态一致 |
| 审核状态 | 当前选择器按发布和校验筛选，审核状态用于平分排序 | 自动发布 `review_status='pending'`。被人工拒绝后必须从候选中排除 | 新增 `review_status <> 'rejected'` 过滤并覆盖测试 |
| 资产对象 | `ASSET_STORAGE_LOCAL_DIR` 下支持 `objects/<key>` 和直接路径 | 上传完成后对象收据、大小和 SHA-256 均一致 | 资产详情、预标注和对象读取均指向同一文件 |

当前 `infer-runner` 的实例分割缺口是本轮核对发现的真实实现差异。设计文档不能把现有 bbox 解码描述成已经支持分割。M2 的分割 ONNX 解码、协议测试和端到端 `ai_draft` 验收是 `yolo_seg` 进入 V1 的必要条件。`Prediction.Polygons` 和 `annotation.Mark.Polygons` 都使用原图像素坐标，禁止输出 `[0,1]` 归一化坐标。

`deploy/harness/infer-runner/app.py` 必须向 `_decode_yolo_onnx` 传入 `task_type`。对 yolo_seg，ONNX 输出按 `(pred, proto)` 处理，预测张量中的 32 个 mask 系数从类别切片中扣除，再用 prototype 解码轮廓并按 letterbox 参数还原到原图像素坐标。`server/internal/service/data_processing.go` 必须把 AssetMetadata.InputSize 贯通到 ModelRef.InputSize，并在 yolo_seg 结果为 polygon、标注任务 geometry_types 只有 mask 时，将轮廓确定性栅格化为原图尺寸的 COCO RLE mask 后写入 GeomMask。该 RLE 遵循既有 `InlineRLEMaxBytes = 64 KiB` 规则，小 payload 内联，超限 payload 溢出到受管对象存储。polygon 任务继续写 GeomPolygon，bbox 任务继续写 GeomBBox。这样 model_selector 选中的 yolo_seg 不会因 mask-only 任务被静默丢弃。

### 5.7 模型资产发布流程

1. `training_job` 进入 `uploading`，控制面接收每个声明文件的分片并计算 SHA-256。
2. 后端读取 `TRAINING_REPORT.json`，核对作业 ID、配方摘要、输入清单摘要、环境摘要、训练状态和输出列表。
3. 在同一数据库事务中创建 `asset(kind='model')` 和 `asset_version` 草稿，写入 `metadata`。其中至少包含下面字段。

```json
{
  "format": "onnx",
  "framework": "ultralytics",
  "task_type": "yolo_detect",
  "classes": ["class_a", "class_b"],
  "input_size": 640,
  "sample_count": 1200,
  "base_model": "yolo11s",
  "split": "train=0.8,val=0.1,test=0.1",
  "metrics": {"map50_95": 0.71, "map50": 0.89},
  "evaluation_context": "<sha256>"
}
```

4. 登记 `asset_file`、上传对象收据并执行 `RefreshAssetManifest`。文件完整、摘要一致、对象可读时把版本设置为 `verification_status='verified'`。
5. 设置 `publication_status='published'`、`published_at=now()`、`review_status='pending'`。这里的 `pending` 表示模型审核状态，不能被解释为文件未校验。
6. 从训练输入创建 `asset_relation`。数据集输入使用 `derived_from`。只有当 `base_model_version_id` 指向平台内已存在的模型资产版本时才创建 `fine_tuned_from`。使用 Ultralytics 官方预训练权重或其他外部权重时不创建没有有效 UUID 来源版本的血缘边。评估数据集只写入 `asset_evaluation`，不重复创建血缘边。
7. 写入一条 `asset_evaluation`，绑定 `training_run_id=training_job.id`、模型版本、评估数据集版本、固定清单摘要、主切分（`split.test > 0` 时为 `test`，`split.test == 0` 时为 `val`）、协议、代码摘要、环境摘要、设备和指标 JSON。`evaluation_context` 与 `asset_evaluation.context_digest` 使用同一个确定性输入结构计算 SHA-256。输入按 UTF-8 JSON canonicalization 编码，字段按固定顺序为 `dataset_version_id`、`dataset_manifest`、`split_manifest_digest`、`recipe_digest`、`model_spec`、`code_sha256`、`environment_sha256`、`protocol`、`device` 和 `metrics_digest`，数组按清单顺序、浮点数使用规范化十进制表示。摘要结果必须是小写 64 位 hex，写入 metadata.evaluation_context 和 asset_evaluation.context_digest。
8. 写入 `asset_audit` 的训练完成、产物验证和模型发布事件，发送 `EventAssetChanged` 与 `training_job:updated` WebSocket 事件。
9. 任何一个文件、报告、摘要、对象收据或指标失败，保持版本为 `draft + pending + pending`，作业标为 `failed`，由清理任务删除未引用的对象。

---

## 6. 跨服务器单机多卡 GPU Worker 与数据传输架构

### 6.1 `training-worker` 守护进程职责

Worker 以独立进程运行，使用固定版本的 Worker 镜像。它不暴露 HTTP 监听端口，所有请求由 Worker 主动发起。

- 启动时读取平台 URL、节点令牌、节点标签、缓存目录、训练镜像摘要和资源上限。
- 通过 `POST /api/training-workers/v1/register` 注册协议版本、节点名称、主机信息、GPU 列表和拓扑。
- 每 15 秒发送 `POST /heartbeat`，包含 NVML 快照、容器状态、缓存容量、磁盘容量、空闲 GPU 和当前作业。NVML 不可用时可以用 `nvidia-smi --query-gpu` 只读补充，不能把未知值伪装成可用值。
- 使用 `POST /claim` 拉取任务。Claim 响应返回作业快照、规范化配方、输入导出 URL、作业短令牌、输出上传参数和租约截止时间。
- 训练期间每 20 秒调用 `/jobs/{jobId}/lease`，并以单调递增序列上报 `/progress`、`/metrics` 和 `/logs`。
- 完成后先上传全部产物，再调用 `/complete`。控制面验收失败时返回明确错误码，Worker 保留最近一次输出用于诊断但不重复发布资产。
- 收到取消响应或本地停止信号时，执行 `SIGTERM → 等待 30 秒 → SIGKILL`，删除训练容器、释放 GPU 槽位，再通过 `/api/training-workers/v1/jobs/{jobId}/complete` 上报 `status=cancelled`。
- 容器退出、Worker 重启或租约失效时，停止向控制面发送旧 Claim 的更新，旧更新必须被服务端条件更新拒绝。

### 6.2 REST 通信协议

| 方法与路径 | 鉴权 | 用途 |
| --- | --- | --- |
| `POST /api/training-workers/v1/register` | 节点令牌 | 首次注册或升级注册。返回 `worker_id`、心跳周期和服务器协议能力。 |
| `POST /api/training-workers/v1/heartbeat` | 节点令牌 | 上报 GPU、磁盘、容器和节点状态。 |
| `POST /api/training-workers/v1/claim` | 节点令牌 | 按标签、显存、卡数、拓扑和镜像能力原子领取作业。 |
| `POST /api/training-workers/v1/jobs/{jobId}/lease` | 节点令牌 + Claim | 续租。 |
| `GET /api/training-workers/v1/jobs/{jobId}/inputs/manifest` | 作业短令牌 | 返回控制面生成的不可变文件清单，逐项含 file_id、rel_path、size、sha256、role。 |
| `GET /api/training-workers/v1/jobs/{jobId}/inputs/files/{fileId}` | 作业短令牌 | 逐文件读取受控对象，支持标准 Range 和断点续传。 |
| `POST /api/training-workers/v1/jobs/{jobId}/progress` | 节点令牌 + Claim | 上报阶段、当前 epoch、step 和百分比。 |
| `POST /api/training-workers/v1/jobs/{jobId}/metrics` | 节点令牌 + Claim | 批量追加指标，按 `sequence` 幂等。 |
| `POST /api/training-workers/v1/jobs/{jobId}/logs` | 节点令牌 + Claim | 追加脱敏日志，按 `sequence` 幂等。 |
| `POST /api/training-workers/v1/jobs/{jobId}/outputs/sessions` | 作业短令牌 | 按 `(job_id, relative_path)` 幂等创建或返回上传会话，返回 `upload_id`、`part_size`、`part_count` 和已完成分片列表。 |
| `POST /api/training-workers/v1/jobs/{jobId}/outputs/parts` | 作业短令牌 | 分片上传产物，支持 `Content-Range`、part SHA-256 和重试。 |
| `POST /api/training-workers/v1/jobs/{jobId}/outputs/complete` | 作业短令牌 | 提交产物清单摘要，触发控制面验收。 |
| `POST /api/training-workers/v1/jobs/{jobId}/complete` | 节点令牌 + Claim | 唯一终态入口，回报 `succeeded`、`failed` 或 `cancelled`。`cancelled` 同时确认容器已终止和 GPU 已释放。 |

所有节点态路由都要求 `X-Training-Worker-ID`、`X-Training-Worker-Generation` 和 Bearer 节点令牌。涉及作业的路由还要求 `X-Training-Claim-Token`。服务端使用工作空间、节点、作业和租约的数据库条件完成二次鉴权。

### 6.3 原子 Claim 与节点匹配

Claim 请求包含下面的资源需求。

```json
{
  "labels": {"gpu_vendor": "nvidia", "zone": "lab-a"},
  "gpu_count": 2,
  "min_free_memory_bytes": 17179869184,
  "require_p2p": true,
  "training_image_digest": "sha256:...",
  "max_runtime_seconds": 86400
}
```

后端在一个事务中执行以下步骤。

1. 锁定活跃 Worker 记录，确认令牌、状态、心跳和协议版本。
2. 读取候选 `queued` 作业，按优先级、创建时间和 ID 稳定排序。
3. 校验节点标签、GPU 数量、最低显存、磁盘、训练镜像摘要和 DDP 拓扑。
4. 对同一节点的 GPU 槽位做原子预留。Worker 报告的有序卡索引必须包含满足要求的连续区间和 P2P 矩阵。
5. 更新作业租约、作业短令牌哈希和节点最近 Claim 时间，再提交事务。
6. 返回一次性执行令牌、输入导出位置、输出上传限制和租约时间。

如果 Claim 事务失败，Worker 继续退避后重试，不能根据本地缓存自行把作业标记为已领取。

### 6.4 单机多卡 GPU 调度策略

- `gpu_count=1` 时一个作业占用一张物理 GPU。多张卡可以并行运行多个单卡作业，默认不允许两个训练作业共享同一张卡。
- `gpu_count>1` 时必须找到连续空闲卡，例如逻辑序列 `[0,1]` 或 `[2,3,4]`。连续性按照 Worker 上报的 `ordered_indices` 定义，不直接假设 PCI 索引连续。
- 只有 `p2p_matrix` 满足要求且所有卡的总显存和最小显存达标时才允许 DDP。Worker 以 `torchrun --nproc_per_node=<gpu_count>` 启动固定入口。
- 容器启动时同时设置 `--gpus 'device=<GPU UUID 列表>'` 和 `NVIDIA_VISIBLE_DEVICES=<GPU UUID 列表>`，防止容器看到未分配的卡。环境变量只由 Worker 生成，配方不能覆盖。
- 训练容器使用 `--ipc=host` 以满足 PyTorch 多进程共享内存需求，同时设置 CPU、内存、进程数、运行时长和临时目录配额。`--privileged`、主机网络、主机根目录挂载和 Docker socket 挂载到训练容器均禁止。
- Worker 只在容器退出、取消确认或租约回收后释放槽位。GPU 显存清理包括容器删除、进程残留检查和 `nvidia-smi` 复核。
- 单卡训练和 DDP 训练使用不同的资源估算。预检必须返回所需显存、CPU、磁盘、预计时间和可匹配节点数。

### 6.5 数据集分发和产物回传

#### 阶段 1，文件清单加并发 HTTP 下载

1. 控制面根据固定的 `dataset_version_id + manifest_digest` 生成作业输入清单 JSON。每项固定含 `file_id`、`rel_path`、`size`、`sha256`、角色和对象键，清单摘要随作业快照下发。
2. Worker 先请求 `/inputs/manifest`，再按 file_id 使用受控短令牌并发下载每个文件。控制面复用 `assetstore.Store.Open(ctx, object_key, ByteRange)`，把 HTTP Range 映射为单文件 ByteRange，响应带单文件大小和摘要头。
3. Worker 每个文件先写入独立的 `.partial` 文件，Range 续传从已写字节偏移继续，完成后校验 size 和 SHA-256，再使用原子目录重命名提交缓存条目。多个 GPU 作业共享缓存时按 dataset manifest key 加 per-key 文件锁，锁内再按 file_id 写临时文件，避免相互踩踏。
4. 本地 LRU 缓存键为 `workspace_id/version_id/manifest_digest`。缓存命中仍做清单校验。达到 `TRAINING_CACHE_MAX_BYTES` 时只删除未被活跃作业引用的最旧条目。
5. 训练输出以 16 MiB 分片上传，允许范围为 5 MiB 到 64 MiB，单文件最多 10000 片。每片带 SHA-256 和 Content-Range，服务端支持幂等重试和断点续传。
6. 输出完成时 Worker 提交整体清单，服务端重新计算整体摘要，确认所有声明文件都存在后才进入资产发布。

当前 `deploy/harness/nginx.conf` 已设置 `client_max_body_size 1g`、`proxy_read_timeout 3600s`、`proxy_send_timeout 3600s`、`proxy_buffering off` 和 `proxy_request_buffering off`。`client_max_body_size` 约束上传请求体，不约束下载响应体。阶段 1 采用逐文件下载和产物分片，仍须遵守上传请求体限制。部署验收必须确认平台宿主机 23000 端口、Nginx 超时和代理不缓冲设置有效。

#### 阶段 2，`ASSET_STORAGE_BACKEND` 预签名演进位

定义统一接口 `TrainingArtifactStore`，至少包含以下方法。

```text
GetDatasetManifest(ctx, ExportRequest) -> Manifest
OpenDatasetFile(ctx, FileID, ByteRange) -> io.ReadCloser
BeginOutput(ctx, JobID, FileSpec) -> UploadSession
WritePart(ctx, UploadSession, Part) -> PartReceipt
CompleteOutput(ctx, UploadSession, Manifest) -> ObjectReceipt
AbortOutput(ctx, UploadSession) -> error
```

V1 的实现继续使用中心 backend 逐文件受控 HTTP 下载和本地对象存储。后续 MinIO/S3 实现由 backend 生成按作业、文件和过期时间绑定的预签名 URL，Worker 直传对象存储，完成回调仍回到 backend。资产对象收据和最终清单摘要保持相同，业务层不感知存储后端变化。

### 6.6 独立部署包草案

未来新增 `deploy/training-worker/docker-compose.worker.yml`，它不引用主平台 Compose 文件。

```yaml
services:
  training-worker:
    image: ${TRAINING_WORKER_IMAGE:?set TRAINING_WORKER_IMAGE}
    restart: unless-stopped
    env_file:
      - .env.worker
    environment:
      PLATFORM_BASE_URL: ${PLATFORM_BASE_URL:?use http://<platform-host>:23000}
      TRAINING_RUNTIME_IMAGE: ${TRAINING_RUNTIME_IMAGE:?set digest-pinned image}
      DOCKER_HOST: unix:///var/run/docker.sock
      TRAINING_CACHE_DIR: /var/lib/aimodel/training/cache
      TRAINING_PRETRAINED_DIR: /var/lib/aimodel/training/pretrained
      TRAINING_ALLOW_NETWORK: "false"
      TRAINING_HOST_DATA_DIR: ${TRAINING_HOST_DATA_DIR:?set an absolute host path shared with child containers}
    deploy:
      resources:
        reservations:
          devices:
            - driver: nvidia
              count: all
              capabilities: [gpu]
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ${TRAINING_HOST_DATA_DIR}:/var/lib/aimodel/training
      - ./worker-config:/etc/aimodel/training:ro
    mem_limit: 1g
    cpus: 2
    logging:
      driver: json-file
      options:
        max-size: "20m"
        max-file: "5"

```

此 Compose 使用 deploy.resources.reservations.devices 的合法 GPU 语法。Worker 通过 Docker-out-of-Docker 使用宿主机 Docker socket 启动同机训练容器。TRAINING_HOST_DATA_DIR 是 Worker 容器和子训练容器共享的唯一宿主机目录来源，Worker 与子容器都将它挂载到 /var/lib/aimodel/training。不能把 Worker 容器内的 /var/lib/aimodel/training 当作宿主机 bind-mount 源路径，也不再声明 worker_cache 具名卷。

Docker socket 权限等同于主机容器管理权限。V1 只允许在专用 GPU 主机运行，并要求节点令牌只授予训练 Worker。生产部署优先使用 rootless Docker socket 或额外的 Docker socket proxy，将允许的操作限制为创建、查询、停止、删除带平台标签的训练容器。训练容器本身永远不挂载 socket。

`.env.worker.example` 至少包含以下字段。

```dotenv
PLATFORM_BASE_URL=http://<platform-host>:23000
TRAINING_WORKER_TOKEN=<one-time-token>
TRAINING_WORKER_NODE_NAME=gpu-lab-a-01
TRAINING_WORKER_LABELS=gpu_vendor=nvidia,zone=lab-a
TRAINING_RUNTIME_IMAGE=registry.local/aimodel-yolo-training@sha256:<digest>
TRAINING_CACHE_MAX_BYTES=549755813888
TRAINING_HOST_DATA_DIR=/srv/aimodel/training
TRAINING_PRETRAINED_DIR=/var/lib/aimodel/training/pretrained
TRAINING_ALLOW_NETWORK=false
TRAINING_MAX_PARALLEL_JOBS=4
TRAINING_MAX_GPU_MEMORY_BYTES=0
TRAINING_JOB_TIMEOUT_SECONDS=604800
DOCKER_HOST=unix:///var/run/docker.sock
```

令牌不写入镜像、不提交 Git、不出现在 Compose 日志。升级使用新镜像摘要和独立 Worker 版本目录。健康检查通过、节点心跳正常、无活动旧容器后再清理旧镜像。回滚只切换 `TRAINING_WORKER_IMAGE` 到上一版已验证摘要，不删除正在运行作业的运行时镜像。

### 6.7 `TrainingService` 与 Pull Worker 状态机

保留现有 `server/internal/trainingexec` 的协议边界。V1 不新增 `PullWorkerExecutor` 去实现旧的 ensure/status/cancel 接口，也不修改 AssetTrainingService 的本地盘执行循环。新增的 TrainingService 直接持有 worker、job、log、metric、cancel proposal 和 artifact upload 的查询与事务，状态机由 Claim、Lease、Heartbeat、Progress、Complete 和清理任务驱动。

TrainingService 的边界方法包括 RegisterWorker、Claim、Lease、AppendProgress、AppendMetrics、AppendLogs、BeginArtifactUpload、WriteArtifactPart、CompleteArtifacts、CompleteJob、ProposeCancel、ConfirmCancel 和 RejectCancel。每个方法都带 workspace、worker、claim_token 或人类 actor 条件。资产发布阶段通过 assetstore.Store 和 AssetService 原语写 asset、asset_version、asset_file、asset_object_receipt、asset_relation、asset_evaluation、asset_audit。

未来的其他远程调度后端可以复用 TrainingService 的作业协议，但必须保留同一租约、GPU 槽位、幂等、状态和产物契约。调度器细节不得暴露给 MCP 或前端。

---

## 7. 后端 REST API、实时同步与前端 UI 规划

### 7.1 REST API 路由表

#### 工作空间用户态接口

| 方法与路径 | 权限 | 说明 |
| --- | --- | --- |
| `GET /api/workspaces/{wsId}/training/capabilities` | 工作空间成员 | 支持的配方、资源边界、当前执行器和存储后端 |
| `GET /api/workspaces/{wsId}/training/datasets` | 工作空间成员 | 可训练数据集版本及阻塞原因 |
| `GET /api/workspaces/{wsId}/training/workers` | 成员只读，管理员看完整硬件 | 节点状态、标签、显存、槽位和最近心跳。普通成员不看令牌与内部地址 |
| `POST /api/workspaces/{wsId}/training/workers` | owner/admin | 创建节点注册令牌，响应只返回一次明文令牌 |
| `POST /api/workspaces/{wsId}/training/workers/{workerId}/rotate-token` | owner/admin | 轮换节点令牌并立即吊销旧令牌 |
| `POST /api/workspaces/{wsId}/training/workers/{workerId}/revoke` | owner/admin | 吊销节点并取消活动 Claim |
| `POST /api/workspaces/{wsId}/training/workers/{workerId}/drain` | owner/admin | 设置节点 draining，拒绝新 Claim。请求 action=resume 恢复 active |
| `POST /api/workspaces/{wsId}/training/preflight` | 工作空间成员 | 使用 Canonical Recipe 进行用户态预检，返回 normalized_recipe、warnings、errors 和资源估算 |
| `GET /api/workspaces/{wsId}/training/jobs` | 工作空间成员 | 分页查询作业和提案 |
| `GET /api/workspaces/{wsId}/training/jobs/{jobId}` | 工作空间成员 | 读取详情、配方、进度、节点、产物、错误和 `pending_cancel_proposal`。列表与会话详情契约也内嵌该字段，结构含 `id`、`reason`、`version`、`proposed_by`、`created_at`，无待处理提案时为 null。 |
| `GET /api/workspaces/{wsId}/training/jobs/{jobId}/metrics` | 工作空间成员 | 分页或序列增量读取曲线数据 |
| `GET /api/workspaces/{wsId}/training/jobs/{jobId}/logs` | 工作空间成员 | 增量读取脱敏日志 |
| `POST /api/workspaces/{wsId}/training/jobs/{jobId}/confirm` | 成员确认权限，禁止 mat_ 智能体 | 将 `proposed` 变为 `queued`，记录确认人和确认时摘要 |
| `POST /api/workspaces/{wsId}/training/jobs/{jobId}/dismiss` | 成员确认权限 | 将提案置为 `cancelled`，释放所有预留资源 |
| `POST /api/workspaces/{wsId}/training/jobs/{jobId}/cancel` | 作业创建者或管理员 | 人类请求取消，进入 `cancelling` |
| `POST /api/workspaces/{wsId}/training/jobs/{jobId}/cancel-proposals/{proposalId}/confirm` | owner/admin 或作业创建者 | 人类确认取消提案，提案置 `confirmed`，作业进入 `cancelling` |
| `POST /api/workspaces/{wsId}/training/jobs/{jobId}/cancel-proposals/{proposalId}/reject` | owner/admin 或作业创建者 | 人类驳回取消提案，提案置 `rejected`，作业保持原状态 |
| `POST /api/workspaces/{wsId}/datasets/{assetId}/versions/{versionId}/training` | 成员，UI 人类请求 | 创建训练提案。仅该人类请求可以在校验通过时使用 `auto_queue=true` |
| `GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/training-runs` | 工作空间成员 | 兼容查看关联的 `asset_training_run` |

#### 智能体 `mat_` 白名单路由

| 方法与路径 | 用途 | 约束 |
| --- | --- | --- |
| `POST /api/daemon/tasks/{taskId}/harness/training` | `/mcp/training` 全部工具桥接 | 由 DaemonAuth 验证 claim，再由 verifyHarnessCapabilityRun 校验 pinned policy、工具名、工作空间和项目范围。只接受策略允许的工具名，提案工具只能落 `proposed`。 |

`/mcp/training` 不直接调用工作空间 proposals、cancel-proposals 或其他写路由。`mat_` 的 TaskPolicyGuard 只负责 X-Actor-Source=task_token 的通用工作空间 GET 派生路由，确认、dismiss、auto_queue、取消确认、节点管理和资产发布都不进入 `mat_` 白名单。工作空间用户态接口由人类会话鉴权。

#### Worker 节点态接口

Worker 路由见 6.2。它们使用节点令牌和作业 Claim，不接受浏览器 JWT 或智能体任务令牌。Worker 路由不经过 MCP。

### 7.2 WebSocket 事件

新增事件类型使用现有事件总线和工作空间过滤。

```json
{
  "type": "training_job:updated",
  "workspace_id": "<uuid>",
  "payload": {
    "job_id": "<uuid>",
    "status": "running",
    "progress_current": 32,
    "progress_total": 100,
    "progress_stage": "training",
    "current_epoch": 32,
    "total_epochs": 100,
    "last_metric_seq": 248,
    "last_log_seq": 912,
    "updated_at": "2026-12-22T08:00:00Z"
  }
}
```

- 作业状态变化发送完整摘要，前端收到后更新 TanStack Query 缓存。
- 指标和日志采用游标增量，WebSocket 只发送 `job_id`、`last_metric_seq` 和 `last_log_seq`，前端再请求增量数据。
- 节点心跳事件只向训练算力节点设置页发送脱敏摘要，不广播令牌、完整拓扑或主机名。
- 作业完成时同时发送 `training_job:updated` 和 `asset:changed`。前端先刷新作业，再刷新模型资产详情。事件名统一使用冒号分隔，和 `server/pkg/protocol/events.go`、`use-realtime-sync.ts` 的前缀分发规则一致。

### 7.3 前端组件规划

#### 设置中心“训练算力节点”

建议新增 `packages/views/settings/components/training-workers-tab.tsx` 和对应查询、Schema、文案，并在 `settings-navigation.ts`、`settings-page.tsx`、`settings-search.ts` 注册设置项。

- 节点表格显示名称、在线状态、标签、GPU 数量、可用显存、占用槽位、Worker 版本和最近心跳。
- 管理员可以注册节点、复制一次性令牌、轮换令牌、吊销节点和设置 draining。
- 节点详细抽屉显示 GPU 型号、显存、P2P 拓扑摘要、预训练缓存摘要和最近错误。
- 令牌只在创建或轮换响应中显示一次，刷新页面后不回显。
- UI 明确提示远程节点需要访问平台宿主机 `23000` 端口，不把内部容器地址展示为配置值。

#### 会话和工单内“训练提案卡片”

建议复用现有提案卡片模式，新增 `training-proposal-card.tsx`。

- 展示数据集名称、版本标签、清单摘要前缀、审核状态、类别数、任务形态、模型规格、epoch、输入尺寸、GPU 数量、节点筛选和预计耗时。
- 展示预检告警，例如类别分层不足、预训练权重未缓存、显存不足或 `yolo_seg` 当前推理解码器版本不满足。
- 参数微调只允许修改白名单字段。编辑后重新调用 `training_preview_recipe` 或用户态预检接口。
- 智能体提案卡片只有“确认训练”“驳回”两个明确的人类动作。确认成功后显示 `queued`，不允许在卡片内模拟节点 Claim。
- 取消提案卡片显示原因、作业版本和提案版本，提供“确认取消”和“驳回取消”两个明确的人类动作。确认前作业保持原状态，确认后进入 `cancelling`，驳回后提案为 `rejected`。
- 取消提案卡片读取作业详情或列表中的 `pending_cancel_proposal`，使用其中的 `id`、`reason`、`version`、`proposed_by` 和 `created_at` 渲染确认内容。
- 确认按钮携带服务端返回的配方摘要和版本号，后端使用乐观锁防止重复点击。
- 参数微调调用 `POST /api/workspaces/{wsId}/training/preflight`，节点 draining 和恢复 active 调用统一的 drain 路由。

#### 训练作业监控页

建议新增 `packages/views/training/` 下的训练作业页面和共享查询组件，并在 `apps/web` 的路由与导出注册点接入。

- 顶部显示状态、作业 ID、数据集、模型规格、节点和取消按钮。
- 中部使用指标增量接口绘制 train/val/test Loss、mAP50、mAP50-95、mask mAP 和学习率曲线。
- 日志区域按 `seq` 增量加载，前端不把日志当作 HTML 渲染。
- 产物区域显示 `best.onnx` 验证状态、模型资产链接、评估指标、报告下载和血缘。
- 失败状态显示可操作错误码，例如 `worker_offline`、`dataset_integrity`、`pretrained_weight_unavailable`、`onnx_validation_failed`。

#### 数据集详情页发起训练

在 `asset.kind='dataset'` 且版本状态满足 `published + verified + approved` 时展示“发起训练”。

- 默认 `auto_queue=false`，由 UI 先创建提案并展示确认表单。
- 用户主动点击“确认并排队”时才发送 `auto_queue=true`，服务端必须确认请求主体是人类会话身份，不能接受 `mat_` 任务令牌。
- 数据集版本切换后清空旧预检结果。页面不允许把草稿数据集传给队列接口。

### 7.4 Zod 与 `parseWithFallback` 契约

所有新增响应先在 `packages/core` 定义 Zod Schema，再由 API 查询使用 `parseWithFallback`。禁止 `as TrainingJob` 之类的类型断言。

建议 Schema 包含以下边界。

```ts
const TrainingJobStatusSchema = z.enum([
  "proposed", "queued", "claimed", "preparing", "running",
  "uploading", "succeeded", "failed", "cancelling", "cancelled",
]).catch("failed");

const TrainingMetricSchema = z.object({
  sequence: z.number().int().nonnegative().default(0),
  epoch: z.number().int().nonnegative().default(0),
  step: z.number().int().nonnegative().default(0),
  split: z.enum(["", "train", "val", "test", "system"]).catch(""),
  metric_name: z.string().default(""),
  metric_value: z.number().finite().default(0),
  recorded_at: z.string().default(""),
});

const TrainingJobSchema = z.object({
  id: z.string().default(""),
  status: TrainingJobStatusSchema,
  title: z.string().default(""),
  progress_current: z.number().int().nonnegative().default(0),
  progress_total: z.number().int().nonnegative().default(0),
  progress_stage: z.string().default(""),
  current_epoch: z.number().int().nonnegative().default(0),
  total_epochs: z.number().int().nonnegative().default(0),
  last_metric_seq: z.number().int().nonnegative().default(0),
  last_log_seq: z.number().int().nonnegative().default(0),
  output_asset_id: z.string().nullable().optional().transform((v) => v ?? null),
  output_version_id: z.string().nullable().optional().transform((v) => v ?? null),
  error_code: z.string().default(""),
  error_message: z.string().default(""),
});
```

Schema 文件应补充 malformed response 测试，未知状态降级到安全状态，缺失数组默认为空，查询缓存按 `workspaceId` 和 `jobId` 隔离。WebSocket 只用于触发 Query patch 或 invalidate，不把全量服务端数据存进 Zustand。

---

## 8. 安全与运维护栏

### 8.1 身份和令牌

- 节点长期令牌使用 SHA-256 哈希存储，原始值只返回一次。设置页只显示短前缀。
- `rotate-token` 递增 `token_generation` 并立即吊销旧注册令牌，只影响后续 heartbeat、claim 和新的节点态请求，在途作业的 execution_token 继续按租约使用。`revoke` 同时吊销注册令牌、作废该节点全部活跃作业的 execution_token，触发取消和 GPU 槽位释放。
- 作业短令牌只允许读取该作业声明的输入和写入该作业声明的输出，带作业 ID、文件角色、过期时间和大小上限。
- 作业短令牌只存哈希，不能放入日志、指标 JSON、报告或 WebSocket。过期令牌由后台扫描索引清理。
- Worker、MCP、用户态 JWT 和智能体 `mat_` 令牌使用不同鉴权中间件，不能互换。

### 8.2 容器与主机隔离

- 训练镜像按摘要固定，Worker 只允许启动配置中的镜像摘要。
- 训练容器使用非 root 用户、只读根文件系统、独立临时目录、CPU/内存/PID/运行时长上限和有限 `/dev/shm` 访问。
- 训练容器只挂载输入只读目录、输出工作目录和预训练权重只读目录。禁止宿主机根目录、Docker socket、数据库凭据和平台环境文件。
- Worker 负责清理已退出容器、匿名卷、临时目录和显存残留。清理失败时节点进入 `draining`，避免继续 Claim。
- 每次完成作业执行 `nvidia-smi` 和容器清单复核。发现残留进程、显存未释放或输出目录逃逸时，标记节点异常并暂停调度。

### 8.3 数据和日志脱敏

- 日志中不输出节点令牌、作业短令牌、Authorization、对象存储签名 URL、数据库 URL、完整对象键中的敏感前缀和用户附件原始路径。
- 训练报告只保存摘要、版本、哈希和受控相对路径，不写宿主机绝对路径。
- 错误消息限制长度，前端展示错误码和清理后的摘要。原始 Worker stderr 只保留在受限运维日志中。
- 数据导出端点拒绝 `..`、绝对路径、符号链接和未登记对象键。分片上传端点拒绝角色篡改、文件名穿越、大小超限和摘要不一致。

### 8.4 镜像、缓存和磁盘维护

- 训练镜像、Worker 镜像和预训练权重使用摘要清单。构建时优先复用满足版本、架构和配置的本地镜像。
- 新镜像健康检查和真实训练冒烟成功后，才删除本次服务替换的旧镜像。仍被活动容器或其他部署引用的镜像必须保留并记录原因。
- Worker 只清理带有 `aimodel.training=true` 标签且不属于活动作业的容器、卷和镜像。不能执行全主机无差别 prune。
- 构建缓存清理保留近期可复用层，重点清理过期失败构建和未引用的大层。清理前后记录镜像和缓存磁盘占用。
- LRU 数据集缓存和预训练缓存分别设上限。清理不删除活动作业引用的目录，不删除唯一的当前版本权重。

---

## 9. 分阶段实施拆解与验收标准

本阶段只提交本文档。以下 Milestone 是审核通过后的实现顺序，每个 Milestone 都可以独立开发、审查和测试。

### M1 数据模型、控制面、MCP 与提案门控

#### 目标

建立独立远程 TrainingService，打通数据集资格检查、模型训练智能体提案、人工确认、作业状态、节点注册、取消提案、日志指标持久化和实时事件。M1 不依赖真实 GPU，可以使用假 Worker 完成协议测试。没有在线 Worker 时，training_preview_recipe、用户态 preflight 和 training_propose_job 仍允许生成带 no_online_worker 告警的 proposed 提案。人类 confirm 仍可将提案转为 queued，作业随后等待 active Worker 上线并显示等待在线 GPU 节点提示，不能把 0 在线节点当作 confirm 的硬阻断。

#### 计划改动文件

- server/migrations/700_training_worker.up.sql 至 729_training_artifact_upload_expiry_idx.up.sql，以及全部同号 .down.sql
- server/cmd/migrate/main.go，登记 4.3 的 concurrentIndexCleanups 精确映射
- server/pkg/db/queries/training_worker.sql、training_job.sql、training_metric.sql、training_job_log.sql、training_cancel_proposal.sql、training_artifact_upload.sql、workspace.sql
- server/pkg/db/generated/，通过 make sqlc 生成
- server/internal/service/training_service.go、training_worker.go、training_recipe.go、training_artifact_store.go
- server/internal/handler/training.go、training_worker.go
- server/internal/events/ 与 server/pkg/protocol/ 中的 training_job:updated 事件
- server/pkg/mcptools/server.go 与新增 server/pkg/mcptools/training.go
- server/internal/handler/data_processing.go 或同等任务桥接文件中的 HarnessTraining
- server/pkg/agentpolicy/catalog.go、parser.go、policy.go
- 新增 server/pkg/agentpolicy/builtins/model-training-v1.yaml，顶层不得包含 allowed_routes
- server/pkg/agentpolicy/policy_test.go、MCP 测试、迁移 lint 测试和训练 Handler 测试

agentpolicy 同步清单必须包含以下内容。

1. 注册 PolicyModelTrainingV1 和 reservedBuiltinPolicyIDs，内置策略在 init 编译失败时能被测试捕获。
2. 解析 training_propose_job、training_propose_cancel 的 requiredConfirmationTools，training_* 工具触发与资产/标注工具同等级的强状态护栏。
3. DeriveAllowedRoutes 只派生训练和资产读取 GET 路由。AllowsRouteForTask 对 task_token 默认拒绝工作空间非 GET 写路由。
4. MCP bridge POST 只由 DaemonAuth 和 verifyHarnessCapabilityRun 保护，不能把它添加为 YAML allowed_routes 或 mat_ 工作空间白名单。
5. CustomMCPServerKey 与 HarnessMCPToolName 的 11 项长度测试固定服务名 training，断言 64 字符上限和超长 12 位 SHA-256 截断。
6. 内置模板绑定前运行 Workspace MCP 服务注册、tools/list 发现和逐工具 schema pin 检查，未 pin 明确返回 unpinned_custom_tool。

#### 自动化测试

- 迁移测试确认 700–729 数字前缀唯一，全部 .up/.down 成对，所有并发索引只含一条 CREATE 语句并仅在 concurrentIndexCleanups 登记，任何 down 文件不登记到 concurrentDownIndexCleanups。
- 配方测试覆盖 Canonical Recipe 未知字段、超范围参数、比例和 seed、数据集状态、清单摘要、幂等键、无在线 Worker 告警和 auto_queue 身份门控。
- Worker Claim 测试覆盖 FOR UPDATE SKIP LOCKED、连续 GPU 选择、数组持久化、释放、租约过期、旧 Claim 409 lease_lost 和 token 轮换。
- MCP 测试覆盖 tools/list、真实工具名、schema pin、mat_ 任务上下文、策略拒绝、提案只能落 proposed、日志游标、取消确认和脱敏错误。
- 状态机测试覆盖确认、dismiss=cancelled、取消提案 confirm/reject、重复确认、重复指标、重复日志、分片幂等和工作空间删除清理。
- 运行 make sqlc、相关 go test、go vet 和 git diff --check。

#### M1 验收

1. 已审核数据集可以创建提案，草稿和未校验数据集被拒绝。
2. 没有在线 Worker 时可以产生带 no_online_worker 的 proposed 提案，人工 confirm 后进入 queued 等待节点上线，前端明确提示等待在线 GPU 节点。
3. 智能体无法调用 confirm、auto_queue、取消确认或直接资产写入。
4. 人类确认后作业进入 queued，假 Worker 可以 Claim、续租、上报日志指标并完成。
5. 前端或 MCP 读取到的状态与数据库一致，重复操作不产生重复作业。
6. 迁移测试和 agentpolicy 内置策略 init 编译测试全部通过。

### M2 独立 training-worker、YOLO 训练镜像与产物发布

#### 目标

实现独立部署 Worker、固定 YOLO 训练镜像、离线权重缓存、单卡并发、多卡 DDP、按 split_manifest 的只读数据视图、逐文件 Range 下载、产物分片回传和模型资产自动发布。training_job 不接入 AssetTrainingService.reconcileTraining，也不实现旧 trainingexec.Executor。

#### 计划改动文件

- deploy/training-worker/docker-compose.worker.yml
- deploy/training-worker/.env.worker.example
- deploy/training-worker/README.zh.md
- deploy/training-worker/worker/ 下的注册、Claim、心跳、容器和缓存实现
- deploy/training-worker/training-image/ 下的固定入口和报告校验
- server/internal/service/training_service.go、training_artifact_store.go
- server/internal/handler/training_worker.go
- server/internal/assetstore/ 或现有 assetstore.Store 的 Range 读取适配
- 新增 server/pkg/annotation/export_yolo.go 中的 WriteYOLOSplitDataYAML
- deploy/harness/infer-runner/app.py 的实例分割 ONNX 解码、task_type 传入、双输出 pred/proto 处理和错误脱敏
- server/internal/inference/executor.go、server/internal/service/asset.go、data_processing.go
- server/pkg/dataprocess/model_selector.go、server/pkg/db/queries/data_processing.sql

#### 必须补齐的推理契约

1. AssetMetadata 增加 InputSize，extractModelMetadata 读取 metadata.input_size，runModelPreannotateJob 写入 inference.ModelRef.InputSize，ONNX 形状仍作为运行时一致性校验。
2. app.py 调用 _decode_yolo_onnx 时传入 task_type。yolo_seg 采用 pred、proto 双输出并扣除 32 个 mask 系数，不把它们算进类别数。
3. 轮廓通过 letterbox 反变换还原到原图像素坐标。Prediction.Polygons 和 annotation.Mark.Polygons 禁止 [0,1] 归一化值。
4. data_processing.go 接受 polygon 标注任务的 polygon 结果。mask-only 任务将 polygon 轮廓按原图尺寸栅格化成 RLE mask 写入 GeomMask，避免 model_selector 选择 yolo_seg 后产生 0 条预标注。

#### 自动化测试

- Worker 协议测试覆盖注册、心跳、Claim、续租、取消、SIGTERM 超时、409 lease_lost 和断线恢复。
- 缓存测试覆盖不可变 manifest、per-key 文件锁、并发逐文件下载、Range 续传、文件哈希和原子目录重命名。
- Compose 测试覆盖 deploy.resources.reservations.devices 的 NVIDIA 语法、DooD 宿主机路径映射和子容器不可见 Docker socket。
- 训练镜像测试覆盖离线权重、配方白名单、split_manifest 不重算、报告 Schema、ONNX 导出和重复运行摘要。
- 资产发布测试覆盖新 artifact upload 表、分片幂等、asset_cleanup_intent、完整上传后创建 draft asset/version，以及发布为 published + verified + pending。
- infer-runner 测试覆盖检测 [N,6]、检测 [4+C,N]、分割 pred/proto、32 系数、多类别、空预测、letterbox 像素坐标和非法输出拒绝。
- 运行 python -m pytest、相关 go test、镜像健康检查和 git diff --check。

#### 真实多卡 GPU 联调清单

- [ ] 节点通过 PLATFORM_BASE_URL=http://<platform-host>:23000 成功注册。
- [ ] Worker 上报 GPU UUID、显存、PCI bus ID 和 P2P 拓扑，设置页状态为 active。
- [ ] 两个 gpu_count=1 作业同时运行在两张不同的卡上，互不看到对方 GPU。
- [ ] 一个 gpu_count=2 作业只看到连续两张被 Claim 的卡，并通过 torchrun 完成 DDP。
- [ ] 当只有一张卡空闲时，gpu_count=2 作业保持 queued，不抢占另一作业。
- [ ] 训练中断后 30 秒内收到 SIGTERM，超时后 SIGKILL，容器删除，显存回落，节点仍可继续 Claim。
- [ ] 数据集按文件清单并发下载，单文件 Range 续传和 SHA-256 校验成功。
- [ ] 训练产物所有 SHA-256 与最终资产文件和对象收据一致。
- [ ] best.onnx 在主平台 infer-runner 中 CPU 加载成功，检测和分割预标注分别写入正确几何类型的 ai_draft。
- [ ] 人工把模型版本置为 rejected 后，模型选择器不再返回它。

### M3 前端 UI、实时同步与端到端验收

#### 目标

完成设置中心节点管理、工单和会话提案卡、作业监控、数据集详情页发起训练、实时指标曲线和 Zod 契约，完成从数据发布到预标注回流的端到端验收。

#### 计划改动文件

- packages/core/api/client.ts
- packages/core/api/training-schemas.ts
- packages/core/api/training-queries.ts
- packages/core/api/training-mutations.ts
- packages/core/api/index.ts
- packages/views/settings/components/training-workers-tab.tsx
- packages/views/settings/components/settings-navigation.ts
- packages/views/settings/components/settings-page.tsx
- packages/views/settings/components/settings-search.ts
- packages/views/training/ 下的训练作业详情、指标和日志组件
- packages/views/chat/components/training-proposal-card.tsx
- packages/views/issues/components/training-proposal-card.tsx 或共享提案卡组件
- packages/views/assets/asset-detail.tsx 和训练发起弹窗
- packages/views/locales/zh-Hans/、en/、fr/、ja/、ko/ 五套训练文案
- packages/views/locales/parity.test.ts
- apps/web 中的路由、导出和设置注册点
- server/internal/events/、前端 WebSocket 事件映射和 Query 缓存更新
- 相关 e2e、组件测试和 API malformed response 测试

#### 自动化测试

- Zod 测试覆盖缺失字段、未知枚举、非法数值、空日志、指标分页和所有状态只含 cancelled 终态。
- preflight 测试覆盖 Canonical Recipe 规范化、no_online_worker 告警、资源估算和清单切分摘要。
- 提案卡测试覆盖参数微调重新预检、重复确认、确认失败回滚、取消提案确认/驳回和无法确认时的明确提示。
- 节点设置测试覆盖令牌一次性显示、rotate-token、revoke、draining、恢复 active 和脱敏硬件信息。
- 作业监控测试覆盖 training_job:updated、asset:changed、WebSocket 只更新游标、指标曲线增量、日志增量、失败和取消状态。
- locale parity 测试覆盖 en、fr、ja、ko、zh-Hans 五套键名完全一致。
- E2E 验收覆盖浏览器创建提案、人工确认、假 Worker 运行、模型资产显示、评估指标显示和预标注入口。

#### M3 验收

1. 产品和工具界面使用 AIModel 命名，工具名、按钮和字段不包含旧品牌或旧运行时名称。
2. 所有新 API 响应都经过 Zod 与 parseWithFallback，没有类型断言绕过。
3. 设置中心可以管理远程节点，且不会泄露节点令牌和宿主机敏感路径。
4. 工单确认卡和数据集详情页的入队权限分离符合 D4。
5. 训练完成后资产详情展示模型文件、指标、报告和血缘，预标注能直接读取 ONNX。
6. 真实单卡并发、多卡 DDP、取消、断线和恢复验收清单全部通过。
7. 迁移、品牌泄露、五语言 parity、Go/Python/前端窄测试和文档引用检查通过。

---

## 10. 本轮文档交付检查

本轮只允许新增本文件，不修改业务源码、迁移、Compose、Nginx 或环境文件。交付前执行下面的检查。审查变更逐条对应表写入 `/tmp/item60-training-plan-r2-changelog.md`，该文件不属于仓库改动。

```bash
bash scripts/check-brand-leak.sh
git status --short
python3 - <<'PY'
from pathlib import Path
p = Path("docs/engineering/model-training-agent-plan.zh.md")
b = p.read_bytes()
assert b.decode("utf-8")
assert b"\xef\xbf\xbd" not in b
assert all(byte in (9, 10, 13) or byte >= 32 for byte in b)
print(f"UTF-8/control-character check passed, bytes={len(b)}, lines={len(b.splitlines())}")
PY
python3 - <<'PY'
from pathlib import Path
import json, re, yaml
p = Path("docs/engineering/model-training-agent-plan.zh.md")
t = p.read_text()
for lang, body in re.findall(r"```(yaml|json)\n(.*?)\n```", t, re.S):
    value = yaml.safe_load(body) if lang == "yaml" else json.loads(body)
    assert value is not None
print("embedded YAML/JSON parse check passed")
PY
python3 - <<'PY'
from pathlib import Path
import re
t = Path("docs/engineering/model-training-agent-plan.zh.md").read_text()
nums = re.findall(r"(?:migrations/|\b)(7(?:0[0-9]|1[0-9]|2[0-9]))_[A-Za-z0-9_]+(?:\.up|\.down)?\.sql", t)
assert set(nums) == {str(n) for n in range(700, 730)}, sorted(set(nums))
assert len(re.findall(r"\b714_", t)) > 0
assert not any(line.startswith("| 714 |") and "execution" in line for line in t.splitlines())
print("migration 700..729 consistency check passed")
PY
```

预期 `git status --short` 只有下面一行。

```text
?? docs/engineering/model-training-agent-plan.zh.md
```

---

## 11. 关键核对结论摘要

- 当前资产目录和数据处理闭环已经具备模型资产、版本、文件、关系、训练授权、训练运行和评估表，新增设计应复用这些事实源。
- 当前最大迁移号是 699。新训练 Worker、作业和指标表应从 700 开始，所有索引按单文件单语句 `CREATE [UNIQUE] INDEX CONCURRENTLY` 规划。
- 当前数据处理服务已经使用 `asset_evaluation` 优先、`metadata.metrics` 回退的模型选择策略，模型训练发布必须同时写两处指标摘要。
- 当前 `infer-runner` 读取 `ASSET_STORAGE_LOCAL_DIR` 下的 ONNX 文件，检测输出已具备兼容路径。实例分割输出仍需要增加 mask prototype 解码，并把轮廓还原到原图像素坐标，这是 V1 的实现验收项。
- 当前主平台 Nginx 在 `23000` 端口提供 `/api/`、`/mcp/` 和前端入口，拥有 1 GiB 请求体上限、3600 秒代理超时和关闭缓冲设置。远程 Worker 配置必须使用宿主机 `23000` 地址。
- 当前 `asset_training_run` 使用本地 `trainingexec` 协议和 scheduler 轮询。`training_job` 使用独立的 `TrainingService` 与 Pull Worker 状态机，共享资产目录原语、对象存储和评估约束，不接入旧的本地盘轮询执行器。
