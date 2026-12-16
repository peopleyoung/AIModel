# Multica 内置标注、资产管理闭环与智能体能力策略方案

- 基线分支：`codex/unified-assets`（`003171d0b`）
- 目标分支：`feat/builtin-annotation-assets`
- 起草日期：2026-12-14
- 文档状态：设计方案（待确认后分阶段实施）

---

## 1. 背景与目标

当前 `codex/unified-assets` 分支中同时存在三套与数据/标注相关的机制：
1. **统一资产管理（Assets M1/M2/M3）**：数据集/模型目录、受管私有存储、SHA-256 核验、血缘与 M3 训练执行。
2. **女娲本体引擎（Nuwa Ontology）**：基于 Python 进程与嵌入模型，从聊天文档抽取 9 文件本体、人工卡片澄清、发布本体版本并绑定到智能体。
3. **外部标注平台对接（CVAT / 外部 MCP）+ 最小标注子集原型（`annotationsubset`）**：前者耦合外部 CVAT 2.18 与外部 MCP；后者寄生在女娲本体与聊天面板中，仅支持文字 ID 下拉选单标签。

本方案的目标是做一次彻底的**收敛与升级**：
- **移除女娲 Python 抽取引擎与外部标注平台（CVAT 等）依赖**，不再要求先抽文档本体，也不再跳出 Multica 做标注。
- **保留并升级“本体约束智能体能力边界”的核心思想**：改用**轻量、声明式、版本化的能力策略文件（Capability Policy / Domain Contract）**，通过 DeepSeek Harness 进程级工具裁剪与服务端 Fail-Closed 鉴权，确保配置为「数据与标注工程师」的智能体**只能执行数据标注相关操作，禁止其他一切业务操作**。
- **把内置标注升级为资产管理的一等能力**：支持 **2D 矩形框（BBox）、多边形（Polygon）、分割掩码（Segmentation Mask）** 与显式负样本标注，补齐批量/ZIP 入库、可视化标注审核台、以及审核后一键产出可训练数据集资产版本的完整闭环。

---

## 2. 现状问题与清理边界

### 2.1 当前代码的核心卡点

| 编号 | 现状问题 | 代码依据（`codex/unified-assets`） | 影响 |
| --- | --- | --- | --- |
| P1 | 查询负责人/成员列表返回 404 | `server/internal/daemon/harness_platform.go:40,267` 白名单与提示词写 `/api/members`，但 `server/cmd/server/router.go:1736` 实际路由是 `GET /api/workspaces/{id}/members` | 智能体无法查询工作区成员与标注负责人 |
| P2 | 批量图片/ZIP 入库断层 | `AssetUploadDialog` 仅单文件上传；`asset_attachment_import.go` 仅按单个 `attachment_id` 原样导入、不解包 `.zip`；`asset.go:35-38` 禁止智能体写资产 | 上传如 `135.zip`（35 张图）后，普通用户无法顺畅登记为数据集版本 |
| P3 | 内置标注被女娲强绑定 | `annotation_subset.go` 强依赖 `harnessOntologyBinding` / `nuwa_agent_config`；`chat-annotation.tsx` 寄生在 `chat-ontology.tsx`；且需手填 `preview_id`/`task_id` | 移除女娲后内置标注完全不可用；交互无法日常使用 |
| P4 | 标注模型与前端能力不足 | `annotationsubset.Mark` 仅有 `{label, note}`；`chat-annotation.tsx` 不渲染原图；`AssetAnnotationDialog` 需手工上传 JSON manifest | 无法支持 2D 框、多边形、分割掩码与看图审阅 |
| P5 | 标注结果无法进入 M3 训练 | `annotation_dataset.records` 单行 JSONB 写回后，既不更新 `asset_version.review_status`，也不产出含标准标注文件的已核验新资产版本 | 标注与资产/训练闭环断裂 |
| P6 | 智能体缺乏真正的能力隔离 | 除受限预标注外，普通运行默认注入万能 `multica_request`（可读写 issues/comments/projects/agents/skills 等）及可选 shell/写文件 | 无法保证“配置完标注工具后，除标注外其他操作一律无法进行” |

### 2.2 明确清理与保留边界

| 类别 | 处置 | 涉及模块与路径 |
| --- | --- | --- |
| **移除：女娲抽取与本体管理** | 删除代码、路由、前端组件；新增迁移下线表或停止读写 | `server/pkg/nuwa/`、`server/internal/handler/ontology*.go`、`packages/views/ontology/`、`packages/core/api/ontology-schema.ts`、`nuwa_extraction`、`nuwa_agent_config`、`/ontologies`、`/agents/{id}/ontology`、`/chat/sessions/{id}/ontology`、`/harness/ontology*` |
| **移除：CVAT 外部对接** | 删除 CVAT 客户端、连接环境变量与 CVAT 导入状态机 | `server/pkg/preannotation/cvat*`、`MULTICA_PREANNOTATION_CONNECTIONS_JSON`、`handler/preannotation.go` 中的 CVAT Snapshot/Import、`docs/engineering/cvat-agent-workflow.zh.md` |
| **保留并演进：统一资产管理** | 完整保留 M1/M2/M3，补齐多图与安全 ZIP 入库 | `server/internal/handler/asset*.go`、`server/internal/service/asset*.go`、`server/internal/assetstore/`、`packages/core/assets/`、`packages/views/assets/` |
| **重构升级：内置标注** | 脱离女娲，拆分为规范关系表与独立工作台，扩展 BBox/Polygon/Mask | 重构 `server/pkg/annotationsubset/` → `server/pkg/annotation/`，重构 `handler/annotation_subset.go` → `handler/annotation.go`，新建 `packages/core/annotations/` 与 `packages/views/annotations/` |
| **可选复用：大图裁片预标注** | 保留裁片调度与逐片回执思想，将输出目标改为写内置 `ai_draft` | `server/pkg/preannotation/` 裁片切分与坐标回映逻辑（移除 CVAT 耦合后按需在 Phase 4 接入） |

---

## 3. 核心架构：轻量声明式「能力策略契约」约束智能体业务边界

> 对应需求：**智能体经过工具配置后有能力进行数据标注相关的操作，但除此之外的其他操作无法进行（以“轻量本体/能力契约文件”严格约束业务能力）。**

### 3.1 为什么用「声明式能力策略文件」替代女娲抽取引擎？

女娲抽取引擎试图从非结构化 Word/Markdown 文档里用嵌入模型 + 多轮问答自动抽取出 9 个本体文件，链路重、稳定性依赖 LLM/Embedding、维护成本高。

而你真正需要的是本体中**最有确定性价值的那一半**：**用一份结构化、版本化、机器强制执行的「领域能力契约（Domain Capability Policy）」定义该智能体能操作哪些业务对象、调用哪些动作、满足什么状态闸门，并把策略之外的一切能力物理关闭。**

### 3.2 能力策略文件格式（Domain Capability Policy）

策略以结构化 YAML/JSON 文件定义（内置版本化模板存放在 `server/pkg/agentpolicy/builtins/`，同时支持工作区管理员在数据库保存覆盖/绑定配置）。

以内置模板 `data-annotation-v1` 为例：

```yaml
schema_version: 1
policy_id: data-annotation-v1
domain: data_annotation
mode: strict_allowlist            # 默认全拒绝（deny-by-default），仅显式声明的能力可用

description: "数据与标注工程师业务能力边界：仅允许查询数据集/成员、发起导入与标注提案、写入 AI 预标注草稿；禁止通用业务写入、Shell、外部 MCP 与人工审核越权。"

# 1. 执行沙箱与宿主能力锁死（与运行时配置取交集，策略侧不可被放宽）
sandbox:
  shell: false                    # 禁用 tool-bash / tool-pwsh / tool-jobs
  write_files: false              # 禁用工作区文件写入（可选按需放开只读）
  read_files: false               # 禁用 tool-fs / tool-fs-search
  skills: false                   # 禁用 tool-skill / skill-filesystem
  external_mcp: false             # 禁止挂载任何外部/工作区自定义 MCP 服务器
  generic_multica_request: false  # 关键：彻底移除万能 multica_request 工具！

# 2. 作用域约束
scope:
  workspace_bound: true           # 强制锁定当前工作区
  project_scope: bound_or_all     # all | bound_project（绑定项目时禁止跨项目访问）
  asset_kinds: ["dataset"]        # 仅可访问 dataset，不可访问 model 资产

# 3. 显式工具白名单（Harness 与 MCP Host 仅暴露以下工具）
allowed_tools:
  # 只读感知
  - multica_read_attachment               # 查看当前对话/任务中的附件像素或文本
  - multica_inspect_zip_attachment        # 只读检查 ZIP 附件目录、图片数量、分辨率与完整性（新增）
  - multica_list_members                  # 查询工作区成员列表（用于选择标注员/审核员）
  - multica_search_assets                 # 仅限 kind=dataset
  - multica_get_asset                     # 仅限 kind=dataset
  - multica_list_asset_versions
  - annotation_get_spec                   # 查询数据集版本的标签体系与标注规范
  - annotation_list_tasks                 # 查询标注任务列表与进度
  - annotation_get_task                   # 查询任务详情、逐图状态与审核反馈
  - annotation_read_image                 # 读取受管数据集版本中的图片像素用于视觉检查/预标注

  # 受控写操作（仅限提案与 AI 草稿，不越权人工审批）
  - annotation_propose_asset_import       # 基于聊天/任务 ZIP 附件生成“待人工确认的入库提案”
  - annotation_propose_task               # 生成“待人工确认的标注任务提案”（含标签定义、图片范围、负责人）
  - annotation_save_ai_draft              # 写入 BBox/Polygon/Mask 的 AI 预标注草稿（强制 source=ai_draft）

# 4. 服务端业务状态机闸门（后端强制校验，不可绕过）
state_guards:
  forbid_asset_direct_write: true         # 禁止直接创建/发布/归档资产或修改文件
  forbid_human_mark_overwrite: true       # AI 草稿只能写 ai_draft，不可覆盖人工 marks
  forbid_review_actions: true             # 禁止调用 submit / approve / return / publish_labeled_version
  allowed_geometry_types: ["bbox", "polygon", "mask"]
  require_human_confirmation_for:
    - annotation_propose_asset_import
    - annotation_propose_task
```

> **说明**：如果该智能体同时需要在 Issue 线程中回复或更新自身任务状态，可在策略的 `context_hooks` 中单独显式放开极窄的受限工具（例如 `issue_reply_current`：仅允许向当前触发的 `task.IssueID` 发评论，禁止读写其他 Issue 或改项目/成员），**仍然不开放通用 `multica_request`**。

### 3.3 四层纵深强制执行机制（为什么“绝不可能越权”）

不能只靠 System Prompt 告诉模型“你不要做其他事”。本方案复用 Multica 现有的 DeepSeek Harness 与 `mat_` 任务令牌架构，落四层硬约束：

```text
Layer 1: 策略定义与配置校验 (agent_capability_policy)
   │ 管理员在智能体设置页绑定策略模板与作用域（如项目 ID）；保存时校验合法性并生成 revision
   ▼
Layer 2: 运行期快照钉住 (Run-Time Policy Pinning)
   │ 任务认领时，服务端将当前策略 JSON + revision 快照写入 agent_task_queue.capability_policy_snapshot
   │ 运行中途若管理员修改或解绑策略，后续受控工具调用直接返回 403
   ▼
Layer 3: DeepSeek Harness 进程级 + MCP 级最小暴露面
   │ (a) server/pkg/harness/profile.go：
   │     通用化现有 AllowedTools 与插件禁用机制（不再仅限 Preannotation/ConnectionTest）：
   │     按 sandbox 配置禁用 tool-bash/pwsh/jobs/fs/fs-search/skill，
   │     写入 lifecycleConfig["allowedTools"] = policy.AllowedTools（精确到 mcp__multica__<name>）
   │ (b) server/internal/daemon/harness_backend.go：
   │     strict 模式下忽略外部 MCP 合并（mcp = nil），对 Permissions 做交集裁剪
   │ (c) server/internal/daemon/harness_platform.go：
   │     tools/list 仅返回策略白名单内的工具（不再默认注入 multica_request）；
   │     tools/call 再次核验调用工具名在白名单内
   ▼
Layer 4: API 服务端 Fail-Closed 中间件 + 领域处理器兜底
   │ (a) server/internal/middleware/auth.go：
   │     识别 mat_ task_token 时读取关联任务的 capability_policy_snapshot 注入 context
   │ (b) 新增 TaskPolicyGuard 中间件：
   │     对所有持有 strict_allowlist 策略的 task_token，只放行策略声明的受控 API 路由；
   │     即使有人拿到 mat_ 直接 curl POST /api/issues、PUT /api/projects、POST /api/asset-training/runs 等，
   │     服务端一律直接返回 HTTP 403 ("operation forbidden by agent capability policy")
   │ (c) 标注与资产 Handler 校验：
   │     验证 harness.Claim{Attempt, DispatchedAt}、policy_revision、project scope、
   │     以及 state_guards（例如严禁 task_token 调用人工审核或正式封版接口）
```

### 3.4 效果对比：启用 `data-annotation-v1` 后智能体能做什么 vs 不能做什么

| 能力项 | 绑定 `data-annotation-v1` 后 | 强制拦断点 |
| --- | --- | --- |
| 检查上传的 `135.zip`（文件清单/图片张数/分辨率/抽样看像素） | **允许** | `multica_inspect_zip_attachment` + `multica_read_attachment` |
| 查询工作区成员列表作为候选标注员/审核员 | **允许** | `multica_list_members` → `GET /api/members` |
| 查询项目下的数据集资产与版本状态 | **允许**（仅 `kind=dataset`） | `multica_search_assets`（后端强制过滤 `kind=dataset`） |
| 发起「将 135.zip 解包导入为数据集」提案（待人工点确认） | **允许**（仅提案） | `annotation_propose_asset_import`（写入提案表，人工确认才真正入库） |
| 发起「创建标注任务」提案（含标签名称/ID/颜色、图片范围、标注员/审核员） | **允许**（仅提案） | `annotation_propose_task`（人工一键确认后创建正式任务） |
| 对数据集图片做 AI 预标注，写入 2D 框 / 多边形 / 掩码草稿 | **允许**（仅写 `ai_draft`） | `annotation_save_ai_draft`（禁止覆盖人工 `marks`） |
| 创建/修改/删除项目、其他任务、智能体、Skill、Autopilot | **禁止** | MCP 不暴露工具 + `TaskPolicyGuard` 返回 403 |
| 执行任意 Shell 命令、读写宿主机文件、调用外部 MCP | **禁止** | `harness.Profile` 禁用插件 + `mcp=nil` |
| 直接发布/归档数据集、发起 M3 模型训练 | **禁止** | `assetAccess` + `TaskPolicyGuard` 返回 403 |
| 替人工提交审核通过、篡改 `review_status=approved` | **禁止** | 仅允许人类会话成员调用审阅与封版接口 |

---

## 4. 资产管理入库体验优化（彻底解决 `135.zip` 场景）

### 4.1 浏览器多文件与文件夹批量上传
改造 `packages/views/assets/asset-transfer.tsx` 与 `packages/core/assets/transfer.ts`：
- 允许在资产草稿版本中一次选择多张图片或整个本地目录（`multiple` / `webkitdirectory`）。
- 保留现有的逐文件 SHA-256 流式计算、分片上传会话与断点续传；前端引入受控并发队列（如并发 3 个文件），展示总进度、单文件状态与失败项重试。
- 单次声明上限沿用现有 1000 文件（或按需提升至 2000，与标注上限对齐）。

### 4.2 受控 ZIP 附件 / 本地 ZIP 安全解包入库
新增两段式（Preview → Commit）受控 ZIP 解包入库接口（仅人工成员可 Commit，与 `asset_attachment_import.go` 同源安全标准）：
1. **预览接口**：`POST /api/workspaces/{id}/assets/{assetId}/versions/{versionId}/zip-imports/preview`
   - 支持来源：`attachment_id`（聊天/任务中已上传的 `.zip` 附件，如 `135.zip`）或已上传到临时会话的本地 ZIP。
   - **安全校验**：
     - 校验 ZIP 魔数与中央目录，拒绝加密压缩包、符号链接、绝对路径与 `..` 路径穿越；
     - 限制单包最大条目数（如 2000）、单文件最大体积（受 `storage.maxFileBytes` 约束）、总解压体积上限与压缩比上限（防 Zip Bomb，如单文件解压后超过上限立即中止）；
     - 仅提取媒体白名单（`.jpg`, `.jpeg`, `.png`, `.webp`, `.bmp`, `.tif`, `.tiff`），跳过 `__MACOSX/`、`.DS_Store` 等垃圾文件并在预览摘要中明示；
     - 逐张解码图片头部获取 `width` / `height` 与真实 MIME 类型，计算每张图的 SHA-256。
   - 返回签名 `preview_token`（15 分钟有效）、提取的图片清单、跳过项清单、总大小。
2. **确认入库接口**：`POST /api/workspaces/{id}/assets/{assetId}/versions/{versionId}/zip-imports/commit`
   - 仅人类成员可调用；校验 `preview_token`、资产版本 `revision`（乐观锁）与来源附件指纹未变化。
   - 服务端流式解压每张图片写入 `ASSET_STORAGE_BACKEND`（受管私有存储），逐张读回核验大小与 SHA-256，写入 `asset_file` 与对象收据；全部成功后草稿版本自动满足 `verification_status = 'verified'`、`files_managed = true`。
   - 同步记录每张图的 `width`、`height`（见第 5 节表扩展），后续标注与 COCO 导出直接复用，无需二次全量解码。

### 4.3 智能体「导入提案」与人工一键确认
当用户在聊天中上传 `135.zip` 并让「数据与标注工程师」处理时：
1. 智能体调用 `multica_inspect_zip_attachment`（只读）检查压缩包，回复用户：确认内含 35 张有效 JPG 图片及分辨率分布，并询问/确认目标数据集名称、标签定义与负责人。
2. 信息齐备后，智能体调用 `annotation_propose_asset_import`（生成一条 `asset_import_proposal` 记录，关联 `attachment_id`、目标项目、建议数据集名/版本标签与是否自动发布）。
3. 聊天界面渲染一张**结构化确认卡片**，人工成员点击「确认导入并创建数据集」：前端以**当前人工身份**调用上述 ZIP 解包入库接口（必要时由管理员同时发布），完成后通知智能体继续后续标注任务提案或 AI 预标注。

### 4.4 修复 `/api/members` 404 Bug
- 在 `server/cmd/server/router.go` 的 workspace-scoped 分组（带 `middleware.RequireWorkspaceMember`）下新增：`r.Get("/api/members", h.ListMembersWithUser)`（复用 `ctxWorkspaceID` 解析工作区，原有 `/api/workspaces/{id}/members` 保持不变以兼容已安装桌面端）。
- 在 Harness MCP 中提供专用的只读工具 `multica_list_members`（返回 `user_id`、`name`、`role`，不暴露敏感邮箱/凭据字段），供 `data-annotation-v1` 策略白名单精确授权。

---

## 5. 内置标注数据模型设计（2D 矩形框 + 多边形 + 分割掩码）

### 5.1 数据库表设计

严格遵循仓库迁移规范（`AGENTS.md`）：
- **不添加外键约束、级联删除或级联更新**，关系完整性与清理在应用层事务内保证；
- **每个索引单独一个迁移文件**，全部使用 `CREATE [UNIQUE] INDEX CONCURRENTLY`；
- 迁移号从 `661` 顺延。

#### 表 1：`agent_capability_policy`（智能体能力策略配置）
```sql
CREATE TABLE agent_capability_policy (
    workspace_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    policy_id TEXT NOT NULL DEFAULT '',          -- 如 'data-annotation-v1'，空表示未启用严格策略
    mode TEXT NOT NULL DEFAULT 'standard'
        CHECK (mode IN ('standard', 'strict_allowlist')),
    project_id UUID,                             -- 可选：限定绑定的项目范围
    config JSONB NOT NULL DEFAULT '{}'::jsonb,   -- 策略覆盖项（如允许的资产标签、几何类型等）
    revision UUID NOT NULL,                      -- 每次保存轮换，用于运行期漂移检测
    updated_by UUID NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 独立迁移：CREATE UNIQUE INDEX CONCURRENTLY agent_capability_policy_agent_idx ON agent_capability_policy (agent_id);
```
同时在 `agent_task_queue` 上复用/新增 `capability_policy_snapshot JSONB` 字段（下线旧 `ontology_binding`），在任务启动时钉住当前策略版本与 `revision`。

#### 表 2：`annotation_spec`（数据集版本级标签与标注规范）
```sql
CREATE TABLE annotation_spec (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    project_id UUID,
    asset_id UUID NOT NULL,
    version_id UUID NOT NULL,                    -- 关联已发布且已核验的源数据集版本
    spec_version TEXT NOT NULL DEFAULT 'v1',
    instructions TEXT NOT NULL DEFAULT '',       -- 标注规范与框选规则说明
    geometry_types TEXT[] NOT NULL DEFAULT '{bbox}', -- 允许的形态子集：bbox / polygon / mask
    labels JSONB NOT NULL,                       -- LabelDefinition[]（见 5.2）
    allow_empty BOOLEAN NOT NULL DEFAULT true,   -- 是否允许显式标记无缺陷负样本
    revision BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 独立迁移：CREATE UNIQUE INDEX CONCURRENTLY annotation_spec_version_idx ON annotation_spec (version_id);
```

#### 表 3：`annotation_task`（内置标注任务）
```sql
CREATE TABLE annotation_task (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    project_id UUID,
    asset_id UUID NOT NULL,
    version_id UUID NOT NULL,                    -- 源数据集版本（通常为 raw v1）
    spec_id UUID NOT NULL,
    title TEXT NOT NULL,
    annotator_id UUID NOT NULL,                  -- 工作区成员 user_id
    reviewer_id UUID NOT NULL,                   -- 工作区成员 user_id（允许配置是否必须与 annotator 不同）
    status TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('proposed', 'draft', 'in_progress', 'awaiting_review', 'returned', 'approved', 'published', 'cancelled')),
    spec_snapshot JSONB NOT NULL,                -- 创建时固化标签体系快照，防中途改标签导致语义漂移
    total_items INT NOT NULL DEFAULT 0,
    completed_items INT NOT NULL DEFAULT 0,
    approved_items INT NOT NULL DEFAULT 0,
    output_version_id UUID,                      -- 封版后产出的新数据集版本 ID（如 labeled v2）
    revision BIGINT NOT NULL DEFAULT 1,
    create_operation_id UUID,                    -- 幂等键
    created_by UUID NOT NULL,
    created_by_type TEXT NOT NULL DEFAULT 'member' CHECK (created_by_type IN ('member', 'agent')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 独立迁移索引：
-- 1. annotation_task_id_idx (id) UNIQUE
-- 2. annotation_task_ws_status_idx (workspace_id, status, updated_at DESC)
-- 3. annotation_task_assignee_idx (workspace_id, annotator_id, status)
-- 4. annotation_task_reviewer_idx (workspace_id, reviewer_id, status)
-- 5. annotation_task_op_idx (workspace_id, create_operation_id) UNIQUE WHERE create_operation_id IS NOT NULL
```
> 注：`status = 'proposed'` 用于承载智能体发起的「待人工确认任务提案」；人工确认后转为 `draft` 并正式锁定图片占用，不占提前锁。

#### 表 4：`annotation_task_item`（逐图标注记录）
```sql
CREATE TABLE annotation_task_item (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    task_id UUID NOT NULL,
    version_id UUID NOT NULL,                    -- 冗余存源 version_id，支撑同版本并发防重占索引
    asset_file_id UUID NOT NULL,                 -- 指向 asset_file.id（受管原图）
    ordinal INT NOT NULL,                        -- 任务内排序序号
    relative_path TEXT NOT NULL,
    image_width INT NOT NULL,
    image_height INT NOT NULL,
    status TEXT NOT NULL DEFAULT 'unannotated'
        CHECK (status IN ('unannotated', 'draft', 'submitted', 'approved', 'returned')),
    is_negative BOOLEAN NOT NULL DEFAULT false,  -- true 表示人工明确确认“无缺陷/负样本”
    marks JSONB NOT NULL DEFAULT '[]'::jsonb,    -- 人工正式标注（BBox / Polygon / Mask 元数据）
    ai_draft JSONB NOT NULL DEFAULT '[]'::jsonb, -- AI 预标注建议（与 marks 物理隔离）
    ai_draft_meta JSONB,                         -- 模型标识、运行 ID、生成时间、疑似区域说明
    review_note TEXT NOT NULL DEFAULT '',
    reviewed_by UUID,
    reviewed_at TIMESTAMPTZ,
    active_lock BOOLEAN NOT NULL DEFAULT true,   -- 任务取消或封版后置 false 释放图片占用
    revision BIGINT NOT NULL DEFAULT 1,
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 独立迁移索引：
-- 1. annotation_task_item_id_idx (id) UNIQUE
-- 2. annotation_task_item_task_ord_idx (task_id, ordinal) UNIQUE
-- 3. annotation_task_item_active_file_idx (version_id, asset_file_id) UNIQUE WHERE active_lock = true
--    （数据库级保证同一数据集版本的同一张图同时只能被一个进行中的任务占用！）
```

#### 表 5：`annotation_review_event`（不可变审核与状态审计日志）
```sql
CREATE TABLE annotation_review_event (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    task_id UUID NOT NULL,
    item_id UUID,                                -- 空表示任务级事件，非空表示单图审阅事件
    actor_id UUID NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('confirm_task', 'submit', 'approve_item', 'return_item', 'approve_task', 'return_task', 'publish_version', 'cancel')),
    task_revision BIGINT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

#### 附：`asset_file` 表轻量扩展
- 在 `asset_file` 增加可选元数据列 `media_width INT`、`media_height INT`（ZIP 解包/图片上传核验时自动填充），避免进入标注台前重复读取图片头部。
- 增加 `asset_import_proposal` 表，用于存储智能体发起的「待人工确认 ZIP 导入提案」（含 `attachment_id`、`target_asset_id`、`suggested_name`、`project_id`、`preview_summary`、`status: pending|confirmed|dismissed|expired`）。

---

### 5.2 标签定义与三种几何形态（BBox / Polygon / Mask）的统一数据结构

#### 标签定义（`LabelDefinition`）
直接满足你的标签三要素（名称、ID、颜色），并补充快捷键与允许形态：
```json
{
  "id": "scratch",
  "name": "表面划痕",
  "color": "#ef4444",
  "hotkey": "1",
  "geometry_types": ["bbox", "polygon", "mask"],
  "description": "工业件表面长度大于 2mm 的线性划伤，紧贴缺陷边缘框选或描边"
}
```
校验规则：`id` 在规范内唯一（匹配 `^[a-zA-Z0-9_-]{1,64}$`），`color` 归一化为 `#rrggbb`，`name` 非空。

#### 统一标注对象 Schema（`AnnotationMark`）
所有坐标均以**原图像素坐标系**存储（左上角为 `(0, 0)`，范围 `[0, image_width]` × `[0, image_height]`），保证缩放/不同显示器下完全一致且无损转 COCO/YOLO。

1. **2D 矩形框（`type: "bbox"`）**
   ```json
   {
     "id": "m_01",
     "label_id": "scratch",
     "type": "bbox",
     "bbox": [120.5, 84.0, 210.0, 95.5],
     "area": 20055.0,
     "origin": "human",
     "score": null,
     "note": ""
   }
   ```
   - `bbox` 采用 COCO 标准 `[x, y, width, height]`，后端强校验 `width > 0 && height > 0` 且在 `[0, image_width]` / `[0, image_height]` 范围内（允许容差裁剪并记录校验）。

2. **多边形（`type: "polygon"`）**
   ```json
   {
     "id": "m_02",
     "label_id": "dent",
     "type": "polygon",
     "polygons": [
       [[100.0, 120.0], [150.5, 118.0], [162.0, 175.0], [95.0, 168.0]]
     ],
     "bbox": [95.0, 118.0, 67.0, 57.0],
     "area": 3180.5,
     "origin": "human",
     "note": ""
   }
   ```
   - `polygons` 为二维环数组（支持多个分离多边形组成同一实例，兼容 COCO `segmentation: [[x1,y1,x2,y2,...]]`）；
   - 每个环至少 3 个顶点，后端自动计算/校验外接 `bbox` 与多边形 `area`（鞋带公式）。

3. **分割掩码（`type: "mask"`）——关键存储策略**
   **原则：绝不把原始二维像素矩阵直接存进 PostgreSQL JSONB！** 采用**混合紧凑存储**：
   ```json
   {
     "id": "m_03",
     "label_id": "oil_stain",
     "type": "mask",
     "mask": {
       "encoding": "coco_rle",
       "size": [1080, 1920],
       "counts": "eNq1...",
       "object_key": null,
       "sha256": "a3f0..."
     },
     "bbox": [410, 300, 180, 220],
     "area": 19420,
     "origin": "human",
     "note": ""
   }
   ```
   - **默认方案（压缩 COCO RLE，内联）**：绝大多数工业缺陷掩码的压缩 RLE 字符串仅几百字节到几 KB，直接内联在 `mask.counts` 中，读写极快，导出 COCO `segmentation` 零转换成本。
   - **大掩码自动外置（对象存储溢出阈值，如 RLE > 64 KiB）**：若高分辨率图（如 5120×5120）出现复杂噪点掩码导致 RLE 超过 64 KiB，服务端将单通道二值/压缩 PNG 掩码写入受管资产存储（`ASSET_STORAGE_BACKEND` 专用 `annotation-masks/` 前缀），`mask.object_key` + `mask.sha256` 指向该对象，前端通过签名 URL 拉取 PNG 解码到离屏 Canvas，数据库始终保持轻量。
   - 同时支持在工作台内把**多边形一键栅格化为掩码**、或把**掩码提取轮廓转为可编辑多边形**，让三类形态流畅协同。

4. **来源溯源字段（`origin`）**
   - `ai_draft`（仅允许存在于 `ai_draft` 字段，不可作为正式审核依据）
   - `ai_accepted`（人工在画布点击“采纳 AI 建议”）
   - `ai_modified`（人工在 AI 建议基础上调整了框/顶点/画笔）
   - `human`（人工纯手绘）

---

## 6. 内置可视化标注工作台与前端架构

严格遵守 `AGENTS.md` 包边界：`packages/core/annotations/`（类型、Zod Schema、`parseWithFallback`、TanStack Query hooks、纯坐标/RLE/多边形工具）→ `packages/views/annotations/`（共享页面与画布组件，无 `next/*` 或 `react-router-dom`）→ `apps/web/` 与 `apps/desktop/` 各自接线路由与标签页。

### 6.1 页面与导航入口
1. **工作区一级入口：`/{workspaceSlug}/annotations`（标注任务中心）**
   - 视图筛选：「待我标注」「待我审核」「待确认提案」「全部任务」；按项目、数据集、状态筛选。
   - 顶部提供「新建标注任务」按钮（直接选已发布且已核验的数据集版本）。
2. **资产详情页集成（`packages/views/assets/asset-detail.tsx`）**
   - 替换原有的手写 JSON `AssetAnnotationDialog`。
   - 对已发布且已核验的 `dataset` 版本，直接展示「标注规范与任务」区块：
     - 可视化编辑标签集（名称、ID、取色器颜色、快捷键、允许形态 BBox/Polygon/Mask、规范说明），**自动读取当前版本的全部 `image/*` 文件**，无需手写文件路径；
     - 一键「创建标注任务」（支持全选未标注图 / 手选子集 / 按数量分批）；
     - 展示该版本关联的所有标注任务进度，以及已封版产出的衍生版本链接。
3. **独立全屏标注工作台：`/{workspaceSlug}/annotations/{taskId}`**
   - 左侧：图片缩略图列表（按状态筛选：未标 / 已标 / AI 待确认 / 退回修改 / 已通过）与整体进度条。
   - 中央：**高性能 2D Canvas 标注画布**
     - 原图通过现有 `POST .../files/{fileId}/download` 签名能力拉取（支持缓存预取下一张图）；
     - 双层渲染：底层原图 + 中层离屏 Mask 叠加层（按标签颜色半透明着彩，可调透明度）+ 顶层矢量层（2D 框与多边形控制点、悬停高亮、标尺十字线）；
     - **交互工具栏**：
       - `V` 选择/移动/编辑控制点
       - `R` 2D 矩形框（拖拽绘制、八方向手柄调整）
       - `P` 多边形（逐点绘制、闭合、拖顶点、边上插点、删点、`Esc` 取消）
       - `B` 分割掩码画笔 & `E` 橡皮擦（可调笔刷大小、填充闭合区域、独立图层按标签隔离，结束一笔自动编码为 RLE）
       - `N` 标记为「无缺陷负样本」
       - `Space + 拖拽` 平移、滚轮以鼠标为中心缩放、`0` 自适应窗口、`Ctrl+Z / Ctrl+Shift+Z` 撤销/重做
       - AI 草稿开关：可叠显当前图的 `ai_draft`（虚线样式），支持「采纳全部 / 采纳选中 / 忽略」一键转入人工 `marks`。
   - 右侧：标签面板（带颜色与数字快捷键 `1-9`）、当前图标注实例列表（显示形态图标/标签/可见性开关/删除）、备注区与审阅区。
   - 底部/顶部操作条：
     - **标注员视角**：自动保存草稿（带乐观锁 `revision` 与未保存提示）、切图（`A/D` 或 `←/→`）、全部完成（或按规则标记负样本）后点击「提交审核」。
     - **审核员视角**：只读检视原图与三类叠加层（支持开关指定标签/透明度），逐图点击「通过」或「退回（必填原因）」，全部通过后任务状态进入 `approved`，出现「封版产出已审核数据集版本」按钮。
4. **聊天内提案卡片（替换旧 `ChatAnnotation`）**
   - 仅当智能体在对话中生成了 `asset_import_proposal` 或 `proposed` 标注任务时，在消息下方渲染简洁的确认卡片（展示文件清单/图片数、标签定义预览、负责人），人工一键确认后直接跳转至资产页或标注工作台，不再把整个标注编辑器塞进聊天窄面板。

---

## 7. 审核封版：产出可训练的数据集资产版本（打通 M3）

当一个标注任务达到 `approved` 状态（或管理员选择同一源版本下多个 `approved` 任务合并封版）时，由有权限的人工成员（`owner` / `admin`）触发：

`POST /api/workspaces/{id}/annotation-tasks/{taskId}/publish-version`

服务端在受控事务 + 异步/同步存储写入流程中执行：
1. **严格前置闸门校验**：
   - 任务状态必须为 `approved`，所有包含的图片均处于 `approved` 且存在有效人工审阅记录（`reviewed_by`、`reviewed_at` 非空）；
   - 绝不接受仅含 `ai_draft` 而无人工确认的图片进入封版；
   - 校验每条 `marks` 的标签 ID 在 `spec_snapshot` 中存在且几何合法。
2. **生成标准化导出产物并写入受管资产存储**：
   - `annotations/coco.json`：完整标准 COCO 1.0 格式（包含 `images`、`categories` 含 `id/name/color`、`annotations` 同时输出 `bbox`、`area`、`iscrowd` 与 `segmentation`——多边形输出点列，掩码输出 COCO RLE）。
   - `annotations/masks/<image_stem>_mask.png`（当存在 `mask` 标注时）：单通道标签索引图（像素值对应类别序号）+ `annotations/label_map.json`。
   - `annotations/yolo/*.txt`（当标注仅含 `bbox` 或开启 YOLO 多边形导出选项时可选生成）。
   - `annotations/review_receipt.json`：不可变审核收据（源版本 ID、任务 ID、标注员、审核员、逐图审阅时间、AI 采纳/修改/手绘统计、规范快照哈希）。
3. **创建并发布新的不可变数据集资产版本**：
   - 在同一资产下创建新版本（如 `v2-labeled`），建立 `asset_relation`：`derived_from → 源版本 v1`；
   - **原图零拷贝复用**：直接引用源版本 `v1` 中已核验的受管对象收据，不重复占用对象存储空间；
   - 新生成的标注产物文件全部经存储写入与 SHA-256 读回核验后入库；
   - 更新版本元数据：`metadata.classes`（自动写入标签名）、`metadata.sample_count`、`metadata.format = "coco"`、`metadata.task_type`（`detection` / `segmentation`）；
   - 服务端计算完整 `manifest_digest`，置：
     - `publication_status = 'published'`
     - `verification_status = 'verified'`（`files_managed = true`）
     - `review_status = 'approved'`（**唯一合法的人工审核通过路径**）
4. **下游 M3 训练零改动对接**：
   - 新产出的 `v2-labeled` 天然满足 `AssetTrainingPanel` 全部校验条件，管理员在详情页填写授权依据即可直接提交训练。

---

## 8. API 与 Harness MCP 接口总览

### 8.1 人类用户 REST API（均经 Zod `parseWithFallback` 与 UUID 校验）

| 方法与路径 | 用途 | 权限 |
| --- | --- | --- |
| `GET /api/members` | 工作区成员列表（修复 404） | 工作区成员 / 策略放行的 task |
| `POST /api/workspaces/{id}/assets/{assetId}/versions/{versionId}/zip-imports/preview` | ZIP 附件/文件安全解包预览 | 人类成员 |
| `POST /api/workspaces/{id}/assets/{assetId}/versions/{versionId}/zip-imports/commit` | 确认 ZIP 解包写入受管存储 | 人类成员 |
| `POST /api/workspaces/{id}/asset-import-proposals/{proposalId}/confirm` | 确认智能体发起的入库提案 | 人类成员 |
| `GET/PUT /api/workspaces/{id}/assets/{assetId}/versions/{versionId}/annotation-spec` | 读取/配置版本标签规范（名称/ID/颜色/几何类型） | 成员读 / owner,admin 写 |
| `GET/POST /api/workspaces/{id}/annotation-tasks` | 查询/创建标注任务 | 成员读 / 人类成员写 |
| `POST /api/workspaces/{id}/annotation-tasks/{taskId}/confirm` | 确认智能体提案任务并锁定图片 | 人类成员 |
| `GET /api/workspaces/{id}/annotation-tasks/{taskId}` | 获取任务详情与统计 | 工作区成员 |
| `GET /api/workspaces/{id}/annotation-tasks/{taskId}/items` | 分页获取任务图片清单与标注状态 | 工作区成员 |
| `PUT /api/workspaces/{id}/annotation-tasks/{taskId}/items/{itemId}` | 保存单图标注（BBox/Polygon/Mask/负样本，带 `revision`） | 指派的标注员（人类） |
| `POST /api/workspaces/{id}/annotation-tasks/{taskId}/submit` | 提交任务审核 | 指派的标注员（人类） |
| `POST /api/workspaces/{id}/annotation-tasks/{taskId}/items/{itemId}/review` | 单图审阅（通过/退回） | 指派的审核员（人类） |
| `POST /api/workspaces/{id}/annotation-tasks/{taskId}/review` | 任务整体审核结论 | 指派的审核员（人类） |
| `POST /api/workspaces/{id}/annotation-tasks/{taskId}/publish-version` | 封版产出已审核新数据集资产版本 | owner / admin（人类） |
| `GET/PUT /api/agents/{id}/capability-policy` | 读取/配置智能体能力策略（替代旧 `/ontology`） | 智能体配置写权限者 |

### 8.2 智能体 Harness 受控接口（受 `capability_policy_snapshot` 严格约束）

| MCP 工具名 | 后端受控端点 | 读写性质 | 策略约束要点 |
| --- | --- | --- | --- |
| `multica_list_members` | `GET /api/members` | 只读 | 返回 `user_id/name/role` |
| `multica_inspect_zip_attachment` | `POST /api/daemon/tasks/{taskId}/harness/zip-inspect` | 只读 | 校验附件归属当前会话/任务，流式检查 ZIP 元数据 |
| `multica_search_assets` / `get` / `versions` | 复用现有资产只读端点 | 只读 | 策略强制叠加 `kind=dataset` 与 `project_id` 过滤 |
| `annotation_get_spec` / `list_tasks` / `get_task` | `POST /api/daemon/tasks/{taskId}/harness/annotation` | 只读 | 校验 `Claim` + `policy_revision` + 作用域 |
| `annotation_read_image` | `POST /api/daemon/tasks/{taskId}/harness/annotation-image` | 只读 | 按受管对象与尺寸上限返回图片像素供视觉预标注 |
| `annotation_propose_asset_import` | `POST /api/daemon/tasks/{taskId}/harness/annotation` | 提案写 | 仅生成 `pending` 提案，不写资产存储 |
| `annotation_propose_task` | `POST /api/daemon/tasks/{taskId}/harness/annotation` | 提案写 | 仅生成 `proposed` 任务，不锁图、不直接开始 |
| `annotation_save_ai_draft` | `POST /api/daemon/tasks/{taskId}/harness/annotation` | 受控写 | 仅写 `ai_draft` 字段，校验标签与几何合法性，不碰人工 `marks` |

---

## 9. 分阶段实施计划与验收标准

### Phase 1：清理退场 + 策略引擎底座 + 成员 404 修复 + 批量/ZIP 入库
**交付内容**：
1. 修复 `GET /api/members` 404，新增 `multica_list_members`。
2. 移除女娲抽取引擎（`pkg/nuwa`、`handler/ontology*.go`、`views/ontology/`）与 CVAT 外部连接配置。
3. 落地「四层能力策略强制执行底座」：`agent_capability_policy` 表、内置 `data-annotation-v1` 策略模板、智能体设置页策略绑定 UI、`harness.Profile` 通用化严格工具裁剪、`TaskPolicyGuard` 服务端 `mat_` 路由拦截中间件。
4. 落地资产批量多文件上传、受控 ZIP 安全解包入库（Preview + Commit）与聊天内「导入提案确认卡片」。

**Phase 1 验收标准**：
- 单元测试 + 集成测试证明：绑定 `data-annotation-v1` 的智能体无法看到 `multica_request`/Shell/写文件，即使伪造调用其他业务 API 也返回 403；
- 上传你的 `135.zip` 后，可在 1 分钟内通过确认卡片或资产页直接解包入库为 `verified` 数据集版本（35 张 JPG + 自动记录宽高）；
- 智能体调用 `multica_list_members` 正常返回负责人列表。

### Phase 2：内置标注数据层重构 + 任务流转 + 基础工作台（2D 矩形框 + 多边形）
**交付内容**：
1. 新增 `annotation_spec`、`annotation_task`、`annotation_task_item`、`annotation_review_event` 迁移、sqlc 查询与领域服务（含并发防重占与几何校验）。
2. 资产详情页集成可视化标签规范配置（名称、ID、颜色、快捷键、形态）；新增「标注任务中心」页面（Web + Desktop）。
3. 实现 Canvas 标注工作台 v1：原图高清缩放/平移、2D 矩形框绘制编辑、多边形绘制编辑、无缺陷负样本标记、撤销重做、乐观锁保存。
4. 实现完整审阅流转：提交审核 → 审核员逐图通过/退回 → 返修重提。

**Phase 2 验收标准**：
- 拿 `135.zip` 入库的 35 张工业图，全流程在 Multica 内创建任务、标注 BBox 与 Polygon、标注员提交、审核员退回一张后修正再通过。

### Phase 3：分割掩码（Mask）编辑 + 封版产出可训练资产版本（闭环 M3）
**交付内容**：
1. Canvas 工作台增加离屏 Mask 掩码层：画笔、橡皮擦、笔刷调节、按标签隔离掩码、多边形 ↔ 掩码互转、前端 RLE 编解码与大掩码对象存储溢出支持。
2. 实现 `publish-version` 封版：零拷贝复用原图、生成标准 `coco.json`（含 `bbox` + 多边形 + RLE）、索引掩码 PNG 与 `review_receipt.json`，产出 `published + verified + review_status=approved` 且带 `derived_from` 血缘的新数据集版本。
3. 端到端验证：从 `v2-labeled` 直接进入现有 M3 `AssetTrainingPanel` 授权并提交训练。

**Phase 3 验收标准**：
- 35 张工业图混合标注 2D 框、多边形与分割掩码 → 审核通过 → 一键封版为 `v2-labeled` → 下载验证 `coco.json` 与掩码 PNG 完整无损 → 在资产页可直接通过训练前置检查。

### Phase 4：智能体视觉预标注协同（AI 草稿直写内置画布）
**交付内容**：
1. 开放 `annotation_read_image` 与 `annotation_save_ai_draft` 给绑定 `data-annotation-v1` 的多模态智能体；在画布中叠显 `ai_draft` 并提供一键采纳/微调/忽略。
2. （按需）将现有大图裁片调度器去 CVAT 化，直接作为内置批量预标注引擎回写 `ai_draft`。

**Phase 4 验收标准**：
- 在聊天中发给「数据与标注工程师」`135.zip` 与缺陷定义 → 智能体检查 ZIP、查负责人、生成导入提案与任务提案 → 人工确认后，智能体将预标注草稿写入内置任务 → 人工在画布复核微调 → 审核封版进入训练。

---

## 10. 风险与关键约束备忘

1. **大分辨率图片与掩码性能**：工业部件图常为 4K–5K 分辨率。画布渲染需使用离屏缓存与视口变换，掩码编码优先采用 COCO 压缩 RLE，单图 RLE 超 64 KiB 自动落受管对象存储，避免 PostgreSQL 行膨胀。
2. **API 向下兼容**：保留旧版 `/api/workspaces/{id}/members` 兼容已安装的 Desktop 客户端；前端所有新响应结构均走 Zod Schema 与 `parseWithFallback`。
3. **测试隔离要求**：新增 Go 集成测试使用 `server/internal/testutil` 与 `dbfx`；策略拦截测试必须同时覆盖“正常允许路径”和“越权 API 返回 403”以及“中途改策略使旧运行立即失效”的边界用例。
4. **安全红线不变**：无论智能体预标注质量多高，AI 产出永远只允许写 `ai_draft`，`review_status = 'approved'` 只能由经过认证的人工审核员在审核全部通过后通过封版接口写入。
