# 共享 MCP 外挂能力与智能体级能力边界策略规划设计文档

- **文档状态**：已确认（按方案 A 独立 `mcp-tools` 容器剥离方案实施）
- **适用分支**：`feat/builtin-annotation-assets-v2`
- **日期**：2026-12-17

---

## 1. 背景与目标

当前系统已经具备了内置 2D 标注工作台、统一资产目录、工作区共享 MCP 服务器（`workspace_mcp_server` + `workspace_mcp_tool_pin`）、以及基于 Daemon Broker 的 Schema v2 能力边界拦截与审计基础设施。但在实际产品形态与使用体验上存在四个需要理顺的问题：

1. **领域工具仍带「平台内置特权」且命名不统一**
   - 此前方案将标注和资产能力作为特殊的 `transport: "builtin"` 内置目录项，工具和服务器名中带有 `multica` 前缀（如 `multica-annotation`、`multica-assets`、`multica_search_assets`、`multica_get_asset` 等），工具描述为英文，与外部接入的共享 HTTP MCP Server 存在双轨差异。
2. **智能体侧存在重复造轮子的 MCP 选择入口**
   - 项目原有 **「智能体 → 能力 → MCP」** 页面（`packages/views/agents/components/tabs/mcp-config-tab.tsx`）已经完整实现了从工作区共享 MCP 库添加服务器、逐个启停（`agent_mcp_server` 表）以及移除的功能。
   - 但当前开启「严格能力边界策略」后，`daemon.go:2548` 和 `harness_backend.go:72` 会直接把 `agent_mcp_server` 合并结果清空（`mcpConfig = nil`），转而在能力策略卡片里又造了一套 `selected_capabilities` 服务器选择器，导致管理员要在两个地方分别选同一批 MCP 服务器。
3. **能力边界策略错放在工作区级设置中**
   - 实际业务中会创建多个承担不同角色的智能体（如「数据标注专员」、「数据集质检员」、「资产检索助手」、「模型评测助手」），每个智能体拥有独立的角色定位、允许调用的工具子集、调用次数上限、策略版本历史与审计日志。
   - 把策略编辑器与审计日志放在「工作区设置 → 能力边界策略」中，既不符合「按智能体定义角色边界」的心智模型，也会让多智能体策略混杂在一起。
4. **通用基础工具与领域外挂能力的边界需清晰**
   - 读取当前会话附件、只读检视 ZIP 压缩包、列出工作区成员属于跨所有角色的通用基础感知工具，不应要求管理员在每个策略中重复声明；其余所有业务领域工具与第三方工具，应全部作为外挂能力配置在工作区的「共享 MCP 服务器」中。

### 核心设计目标

| 维度 | 目标形态 |
| --- | --- |
| **外挂能力供给** | 数据标注与资产目录不再作为「平台内置能力目录」，而是作为标准 **Streamable HTTP MCP 服务器** 外挂配置到「工作区设置 → MCP 服务器」；**命名完全去除 `multica`**，**全部能力与工具说明采用中文**。 |
| **通用基础工具** | 3 个只读通用工具免声明、全智能体自动可用（同样受 Broker 参数校验与审计记录约束），名称去 `multica_`、采用中文说明。 |
| **不重复造轮子** | **直接复用现有「智能体 → 能力 → MCP」中的「从工作区添加」入口**（`agent_mcp_server` 表）来决定智能体挂载哪些共享 MCP 服务器；消除平行的服务器选择器。 |
| **智能体级边界策略** | **移除工作区设置中的「能力边界策略」Tab**；在每个智能体的 **「设置 → 能力边界策略」** 下提供该智能体专属的边界控制台（可视化工具粒度勾选 + 专属 YAML/JSON 版本管理 + 专属 Broker 审计日志）。 |
| **运行时安全闭环** | 严格能力边界模式下，智能体已分配且启用的共享 HTTP MCP 服务器中，仅经策略放行且在工作区钉选审批的工具，统一通过 Daemon `RemoteMCPBroker` 代理执行，隐藏真实凭据、防 Schema 漂移、限频并全量审计。 |

---

## 2. 现有「智能体 → 能力 → MCP」入口复用检测结论

经过对前后端与 Daemon 完整链路的核查：

| 链路环节 | 现有实现位置 | 现状评估 | 改造方式 |
| --- | --- | --- | --- |
| 工作区共享 MCP 库 | `workspace_mcp_server`、`packages/views/settings/components/mcp-tab.tsx` | ✅ 可复用（支持写只读密钥保护、HTTP MCP 发现与 Schema 钉选 `workspace_mcp_tool_pin`） | 删除临时引入的 `builtin` 目录区块与 `transport: "builtin"` 特判，回归纯外挂共享 MCP 库。 |
| 智能体分配共享 MCP | `agent_mcp_server`、`packages/views/agents/components/tabs/mcp-config-tab.tsx` | ✅ UI 与 API 完整可用（下拉选择工作区服务器、单智能体启用开关、移除） | **直接复用为唯一服务器挂载入口**；移走塞在底部的策略卡片；在严格边界模式下为每行展示策略放行摘要与跳转链接。 |
| 标准模式任务派发 | `server/internal/handler/daemon.go:2551`、`server/pkg/harness/profile.go:158` | ✅ 标准模式已自动挂载已启用的 `agent_mcp_server` | 保持兼容；对指向本平台托管 MCP 路由的请求补齐运行时安全上下文。 |
| 严格边界模式任务派发 | `server/internal/handler/daemon.go:2548`、`server/internal/daemon/harness_backend.go:70` | ❌ 存在断层：直接清空 `mcpConfig` 且未与 `agent_mcp_server` 关联 | **改造打通**：严格模式直接从该智能体已分配且启用的 `agent_mcp_server` 与智能体专属策略的交集中构建 `CustomConnections`，统一走 `RemoteMCPBroker`。 |
| 标注与资产工具实现 | `server/internal/daemon/harness_platform.go`、`harness_platform_assets.go` | ❌ 硬编码在 Daemon 平台内，非标准 HTTP MCP 端点 | **外挂化改造**：在后端暴露标准 Streamable HTTP MCP 路由 `POST /mcp/annotation` 和 `POST /mcp/assets`，工具名去 `multica`、说明全中文。 |

---

## 3. 总体架构与单一事实来源

### 3.1 三层职责分离（Single Source of Truth）

```
第 1 层：工作区设置 → MCP 服务器（共享外挂能力库，管理员维护）
  ├── 注册外挂 Streamable HTTP MCP 服务器（如 data-annotation、asset-catalog、外部视觉/算法服务）
  ├── 写只读保存 URL 与鉴权 Header（浏览器永不回显密钥）
  └── 「发现并钉选工具」：调用 tools/list，人工审核中文说明与 JSON Schema，批准并钉死 SHA-256 摘要

          ▼  管理员/智能体所有者按需挂载（复用现有入口，不重复造轮子）

第 2 层：智能体详情 → 能力 → MCP（该智能体挂载了哪些共享服务器）
  ├── 使用现有「从工作区添加」下拉菜单绑定共享 MCP 服务器（写入 agent_mcp_server）
  ├── 单个服务器启停开关（enabled）与移除
  └── 严格边界模式下显示策略放行状态徽标（例如「策略已放行 5/7 个工具」），一键跳转「设置 → 能力边界策略」

          ▼  按智能体角色精细化收口权限与审计

第 3 层：智能体详情 → 设置 → 能力边界策略（该智能体专属的策略、版本与审计）
  ├── 模式切换：标准模式 / 严格能力边界
  ├── 通用基础工具提示条（3 个只读工具免声明自动可用）
  ├── 可视化工具边界配置：针对第 2 层已分配且启用的共享服务器，勾选允许调用的具体工具 + 设置单工具 max_calls
  ├── 策略源码与版本：该智能体独立的 YAML/JSON 编辑器、上传、校验、不可变版本（v1, v2...）、回滚与弃用
  └── 调用审计日志：仅展示当前智能体的 Broker 放行/拦截/漂移/超限记录与脱敏参数
```

### 3.2 关键一致性规则

1. **分配是前提，策略是收口**：
   - 在严格能力边界模式下，一个外挂工具只有在同时满足以下 **4 个条件** 时才允许执行：
     1. 所属 MCP 服务器存在于当前工作区 `workspace_mcp_server` 中且为 `http` 传输；
     2. 该服务器已在当前智能体的「能力 → MCP」中被分配且处于 **启用（`enabled = true`）** 状态；
     3. 该工具已在工作区 MCP 设置中被 **发现并批准（`workspace_mcp_tool_pin.approved = true`）** 且有有效 `schema_digest`；
     4. 该工具已在当前智能体的「设置 → 能力边界策略」生效版本中被 **明确放行**（可视化勾选或 YAML 声明）。
2. **动态联动与 Fail-Closed**：
   - 如果管理员在「能力 → MCP」中**停用或移除**了某个共享服务器，即使该服务器曾出现在智能体策略版本中，下次任务派发（`pinTaskCapabilityPolicy`）也会自动将其排除（或在策略校验时给出明确告警，绝不静默放行）。
   - 如果工作区撤销了某个工具的批准或远端服务 Schema 发生漂移，Daemon Broker 启动/调用时立即 **Fail-Closed 拦截** 并记录 `denied_drift` / `denied_policy` 审计事件。
   - **已运行中的任务不受中途修改影响**：任务派发时将完整生效策略与批准工具摘要（不含任何明文凭据）钉死到 `agent_task_queue.capability_policy_snapshot`。

---

## 4. 外挂共享 MCP 服务设计（去 `multica` + 全中文）

### 4.1 端点设计与独立容器剥离方案（方案 A — 已确认）

独立新增一个极轻量的无状态 Go 服务 **`server/cmd/mcp-tools`**，在 `deploy/harness` 中作为独立的 `mcp-tools` 容器运行：

- **完全剥离**：`mcp-tools` 容器**不连接 PostgreSQL 数据库、不挂载数据卷、不共享主后端进程**，仅作为纯外挂能力适配层，通过 HTTP 回调主后端现有业务 API 执行标注与资产操作；
- **标准协议**：遵循 Streamable HTTP MCP（JSON-RPC 2.0：`initialize`、`notifications/initialized`、`tools/list`、`tools/call`），与后续任何第三方或算法容器接入方式完全一致；
- **后续扩展零改表、零改主后端**：新增第 N 个外挂能力容器时，无需修改主后端代码或数据库结构，只需在「工作区设置 → MCP 服务器」添加其 URL 并完成发现钉选即可。

| 共享服务器建议名称 | 独立容器端点路径 | 中文服务定位 | 工具数量 |
| --- | --- | --- | --- |
| `data-annotation` | `POST /mcp/annotation` | 数据标注服务（标注规范、任务、读图、导入/建任务提案、AI 预标注草稿） | 7 |
| `asset-catalog` | `POST /mcp/assets` | 资产目录服务（数据集/模型检索、详情、版本列表、血缘追踪） | 4 |

> **部署网络拓扑（`23000` 端口）**：
> - `mcp-tools` 容器监听内网 `8090` 端口，仅通过内部 `BACKEND_BASE_URL=http://backend:8080` 回调主后端鉴权业务接口；
> - `proxy`（Nginx `23000`）将 `/mcp/` 反向代理至 `http://mcp-tools:8090/mcp/`，使容器内 Backend 发现与宿主机 Daemon Broker 均可通过统一地址 `http://127.0.0.1:23000/mcp/annotation` 与 `http://127.0.0.1:23000/mcp/assets` 访问（同时容器内支持 `http://mcp-tools:8090/mcp/...`）。

### 4.2 工具清单、命名规范（零 `multica`）与全中文说明

#### 服务一：`data-annotation`（`POST /mcp/annotation`）

| 工具名 | 风险级别 | 默认调用上限 | 中文能力说明（`description`） | 核心入参（JSON Schema） |
| --- | --- | --- | --- | --- |
| `annotation_get_spec` | `read` | — | 读取指定数据集资产版本的标注规范（标签定义、几何类型与标注要求）及图片清单摘要。 | `asset_id`（必填）, `version_id`（必填） |
| `annotation_list_tasks` | `read` | — | 列出当前工作区的标注任务，可按数据集版本或任务状态筛选。 | `version_id`, `status` |
| `annotation_get_task` | `read` | — | 查看单个标注任务的详细信息、图片列表与审核进度。 | `task_id`（必填） |
| `annotation_read_image` | `read` | `200` | 读取标注任务中指定图片的像素内容，用于视觉识别与预标注分析。 | `task_id`（必填）, `item_id`（必填） |
| `annotation_propose_asset_import` | `write` | `10` | 发起 ZIP 压缩包导入数据集的人工确认提案；需成员在对话确认卡中批准后才真正解包并校验入库。 | `attachment_id`（必填）, `name`（必填）, `version_label`, `project_id`, `auto_publish` |
| `annotation_propose_task` | `write` | `10` | 为已发布且校验通过的数据集版本发起标注任务创建提案（支持矩形框、多边形、分割掩码），需人工确认后生效。 | `asset_id`, `version_id`, `title`, `annotator_id`, `reviewer_id`（必填）及 `labels`, `geometry_types`, `instructions`, `allow_empty`, `file_ids`, `operation_id` |
| `annotation_save_ai_draft` | `write` | `200` | 为单张标注图片保存 AI 预标注草稿（矩形框、多边形或掩码），绝不覆盖人工已保存或已审核的标注结果。 | `task_id`（必填）, `item_id`（必填）, `marks`（必填）, `note` |

#### 服务二：`asset-catalog`（`POST /mcp/assets`）

| 工具名（已去 `multica_`） | 风险级别 | 默认调用上限 | 中文能力说明（`description`） | 核心入参（JSON Schema） |
| --- | --- | --- | --- | --- |
| `asset_search` | `read` | — | 检索当前工作区的共享数据集与模型资产目录，支持按资产类型、发布状态、校验状态、审核状态、项目、标签与关键词筛选（不拉取原始大文件）。 | `search`, `kind`, `publication`, `format`, `framework`, `task_type`, `verification`, `review`, `project_id`, `tag`, `sort`, `cursor`, `limit` |
| `asset_get` | `read` | — | 读取单个资产及其指定版本的元信息、发布状态、校验结果、审核状态与存储位置声明。 | `asset_id`（必填）, `version_id` |
| `asset_list_versions` | `read` | — | 列出指定资产的版本声明列表与分页游标，用于定位待标注或已封板的数据集版本。 | `asset_id`（必填）, `cursor`, `limit` |
| `asset_get_lineage` | `read` | — | 查看指定资产的直接上游来源版本血缘声明关系（如标注产出数据集对应的原始数据集版本）。 | `asset_id`（必填）, `cursor`, `limit` |

> **说明**：所有 JSON Schema 字段的 `description` 也均采用简洁准确的中文描述，确保在「发现并钉选工具」界面和模型上下文中统一为中文。

#### 通用基础工具（免声明，全智能体自动可用）

由 Daemon 本地平台底座自动提供，无需在共享 MCP 服务器和能力边界策略中声明，但在严格模式下仍经过 Broker 参数 Schema 校验与审计记录：

| 新工具名（已去 `multica_`） | 原工具名 | 中文能力说明 |
| --- | --- | --- |
| `read_attachment` | `multica_read_attachment` | 读取本次运行已授权的附件内容（图片直接返回像素数据）。 |
| `inspect_zip_attachment` | `multica_inspect_zip_attachment` | 只读检视本次运行已授权的 ZIP 压缩包（返回图片数量、分辨率、格式、跳过项与 SHA-256），不写入存储。 |
| `list_workspace_members` | `multica_list_members` | 列出当前工作区成员信息（用户 ID、姓名、角色），便于选择负责人、标注员与审核员。 |

> **提示词与测试同步**：同步更新 `harness_backend.go`（压缩包启动提示文本）、`harness_platform.go`、`server/pkg/agentpolicy/catalog.go` 以及相关 Go 单测中的工具名引用，确保工具名一致无残留。

### 4.3 外挂 MCP 端点的双阶段安全鉴权设计

外挂 MCP 端点 `POST /mcp/annotation` 与 `POST /mcp/assets` 面对两类调用者，均必须严格鉴权，且不能泄露密钥：

1. **阶段 A：发现工具（`initialize` / `tools/list`）**
   - 场景 1：管理员在「工作区设置 → MCP 服务器」点击「发现并钉选工具」；
   - 场景 2：Daemon `RemoteMCPBroker` 在任务启动时实时调用 `tools/list` 校验远端 Schema 摘要是否漂移。
   - **鉴权方式**：
     - 服务端校验请求头（支持以下任一合法凭据）：
       - 有效的任务短期令牌 `Authorization: Bearer <task_daemon_token>`（Daemon Broker 启动时自动携带）；
       - 有效的服务端内部发现密钥或管理员共享 MCP 配置中的访问令牌（如 `X-MCP-Token` / `Authorization: Bearer <token>`，支持工作区管理员在添加服务器时选填或使用部署环境变量 `INTERNAL_MCP_SHARED_SECRET` / 服务端内网回环发现凭证）；
     - 仅允许 `initialize`、`notifications/initialized`、`tools/list` 在无任务上下文时返回只读工具定义；`tools/call` **严禁**仅凭静态发现密钥执行，必须携带有效的运行时任务令牌与任务声明！
2. **阶段 B：执行工具（`tools/call`）**
   - **强校验机制**：
     - Daemon `RemoteMCPBroker`（`server/internal/daemon/remote_mcp_broker.go`）在代理转发时，针对当前运行任务自动附带运行时凭据头（仅当目标端点为受信任的本平台 API 基址时注入，绝不向任意第三方公网服务器泄露任务令牌！）：
       - `Authorization: Bearer <task.RemoteMCPDaemonToken>`
       - `X-Task-ID: <task.ID>`
       - `X-Task-Attempt: <task.Attempt>`
       - `X-Task-Dispatched-At: <task.DispatchedAt>`
     - 服务端 `/mcp/annotation` 和 `/mcp/assets` 处理 `tools/call` 时：
       1. 校验 `task.RemoteMCPDaemonToken` 合法性并解析任务行 `agent_task_queue`；
       2. 校验 `attempt` + `dispatched_at` 声明匹配当前活跃执行租约（防止重放或已取消任务继续调用）；
       3. 从任务本身解析 `workspace_id`、`agent_id`、`chat_session_id`、以及钉死的 `capability_policy_snapshot`（模型入参永远无法指定或覆盖 `workspace_id` / `task_id`）；
       4. 二次校验 `project_id` 范围约束、禁止审核/禁止直接覆盖人工标注等状态机不变量（例如 `annotation_save_ai_draft` 仍严格走 `ai_draft` 通道，绝不覆盖人工 `marks`）。

3. **内网回环地址访问策略（SSRF 防护）**：
   - `remotemcp.ValidateCustomMCPEndpoint` 默认阻止内网/回环 IP 以防 SSRF。
   - 当共享 MCP Server 的 URL 与当前部署的后端自身内网地址匹配（如部署配置中 `MULTICA_CUSTOM_MCP_ALLOWED_HOSTS` 包含 `backend` / `127.0.0.1`），通过现有白名单环境变量放行，同时禁止重定向（`CheckRedirect` 拦截），兼顾安全性与同机部署可用性。

---

## 5. 智能体级能力边界策略设计

### 5.1 数据库迁移设计

严格遵循仓库规则（**无外键、无级联、并发索引单语句迁移文件**），新增 3 个迁移文件（编号 `690`–`692`，并注册到 `server/cmd/migrate/main.go`）：

#### `690_agent_capability_policy_version.up.sql`
```sql
CREATE TABLE IF NOT EXISTS agent_capability_policy_version (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL,
    agent_id        UUID NOT NULL,
    version_num     INT  NOT NULL CHECK (version_num >= 1),
    schema_version  INT  NOT NULL DEFAULT 2,
    title           TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    source_format   TEXT NOT NULL CHECK (source_format IN ('visual', 'yaml', 'json')),
    raw_source      TEXT NOT NULL,
    compiled_policy JSONB NOT NULL,
    content_sha256  TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deprecated')),
    created_by      UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

#### `691_agent_capability_policy_version_unique_idx.up.sql`
```sql
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_capability_policy_version_agent_num
    ON agent_capability_policy_version (agent_id, version_num);
```

#### `692_agent_capability_policy_version_list_idx.up.sql`
```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_capability_policy_version_agent_created
    ON agent_capability_policy_version (agent_id, created_at DESC);
```

> **数据清理维护**：在删除智能体或删除工作区的事务中（应用层清理，不依赖 FK），同步清理对应 `agent_capability_policy_version` 记录。旧表 `workspace_capability_policy` 不强行 DROP 以保证向下迁移与存量平滑，但不再作为工作区设置入口对外暴露。

### 5.2 智能体当前生效绑定（`agent_capability_policy` 复用）

现有 `agent_capability_policy` 表无需修改结构，语义进一步收束为每个智能体的「当前生效策略指针」：
- `mode = "standard"`：标准模式（`policy_version_id = NULL`）。
- `mode = "strict_allowlist"`：严格能力边界模式，`policy_version_id` 指向该智能体在 `agent_capability_policy_version` 中的某一条活跃不可变版本（`status = 'active'`），`project_id` 可选限定项目范围。
- **重要优势**：无论是通过**可视化勾选**保存，还是通过 **YAML/JSON 编辑器**发布，后台都会统一编译出标准 Schema v2 YAML 源码与 `compiled_policy`，生成一条带自增 `version_num` 和 `content_sha256` 的不可变版本并激活。可视化模式与源码模式 100% 互通——勾选保存后切到源码页就能看到生成的规范 YAML，也可随时回滚到任意历史版本！

### 5.3 Schema v2 策略规范变化

由于标注与资产能力全部迁移为外挂共享 HTTP MCP Server，智能体策略的 YAML/JSON 格式变得更加简洁统一：

```yaml
schema_version: 2
policy_id: data-annotator-boundary
domain: data_annotation
mode: strict_allowlist
title: 数据标注专员能力边界
description: 仅允许读取资产目录、读取标注图片并提交 AI 预标注草稿与人类确认提案，禁止 Shell、文件写入与审核操作。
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
allowed_custom_tools:
  - server: data-annotation
    tools:
      - name: annotation_get_spec
      - name: annotation_list_tasks
      - name: annotation_get_task
      - name: annotation_read_image
        max_calls: 200
      - name: annotation_propose_asset_import
        max_calls: 10
      - name: annotation_propose_task
        max_calls: 10
      - name: annotation_save_ai_draft
        max_calls: 200
  - server: asset-catalog
    tools:
      - name: asset_search
      - name: asset_get
      - name: asset_list_versions
state_guards:
  forbid_asset_direct_write: true
  forbid_human_mark_overwrite: true
  forbid_review_actions: true
  allowed_geometry_types:
    - bbox
    - polygon
    - mask
  require_human_confirmations:
    - annotation_propose_asset_import
    - annotation_propose_task
```

**校验规则增强**：
1. 安全护栏不变量保持不变（`sandbox.*` 必须全为 `false`，禁止降级 `state_guards`）；
2. `allowed_custom_tools` 中引用的每个 `server` 必须满足：
   - 存在于当前工作区 `workspace_mcp_server` 且为 `http` 传输；
   - **已分配给当前智能体且处于启用状态**（`agent_mcp_server.enabled = true`），若未分配则给出精确行号报错提示「请先在当前智能体的『能力 → MCP』中分配并启用该共享 MCP 服务器」；
   - 每个 `tool.name` 已在工作区 `workspace_mcp_tool_pin` 中钉选并批准（`approved = true`）。
3. `allowed_builtin_tools` 在 Schema v2 中不再要求必填（允许为空），免声明的 3 个通用只读工具自动并入 `EffectiveBuiltinToolNames()`。

---

## 6. 后端 API 契约设计

### 6.1 新增智能体级能力边界接口（挂在 `/api/agents/{id}/...`）

| 方法与路径 | 权限要求 | 功能说明 |
| --- | --- | --- |
| `GET /api/agents/{id}/capability-policy-workspace` | 可访问该智能体的工作区成员 | 聚合返回该智能体能力边界页所需的全部数据：<br>1. `current`：当前生效策略绑定（mode、active version、project_id）；<br>2. `versions`：该智能体的不可变策略版本历史列表；<br>3. `universal_tools`：免声明的 3 个通用基础工具（中文名与说明）；<br>4. `assigned_mcp_servers`：**该智能体在「能力 → MCP」中已分配的共享 HTTP MCP 服务器列表**（含 `enabled` 状态及每台服务器上工作区已批准的 `tools`、风险级别、中文说明、默认调用上限）。 |
| `POST /api/agents/{id}/capability-policies/validate` | 拥有编辑该智能体权限（管理员/所有者，且非 Agent 令牌） | 校验当前智能体的 YAML/JSON 源码：检查语法、Schema v2 护栏、以及所有引用服务器均已分配给该智能体且工具已批准，返回 `valid`、`content_sha256`、`compiled_policy` 与行列号级 `errors`。 |
| `POST /api/agents/{id}/capability-policies` | 同上（人类操作者） | 为当前智能体发布一个新的不可变策略版本（支持 `source_format: "visual" | "yaml" | "json"`），入参 `activate: true` 时在同一事务中立即设为该智能体的当前生效策略。 |
| `POST /api/agents/{id}/capability-policies/{versionId}/deprecate` | 同上 | 弃用当前智能体的某个历史策略版本（不可再新激活）。 |
| `PUT /api/agents/{id}/capability-policy` | 同上 | 切换该智能体的运行模式（切换回 `standard` 模式、切换到该智能体的某个已有活跃版本 `policy_version_id`、或修改 `project_id` 作用域）。 |
| `GET /api/agents/{id}/capability-audit` | 可访问该智能体的工作区成员 | 查询**当前智能体专属**的 Broker 调用审计日志（支持 `status`、`server_name`、`tool_name`、`limit` 筛选），直接命中现有索引 `idx_capability_broker_audit_agent_created`。 |

### 6.2 新增外挂标准 HTTP MCP 路由

| 方法与路径 | 说明 |
| --- | --- |
| `POST /mcp/annotation` | 标准 Streamable HTTP MCP 端点：数据标注服务（7 个中文工具）。 |
| `POST /mcp/assets` | 标准 Streamable HTTP MCP 端点：资产目录服务（4 个去 `multica_` 中文工具）。 |

### 6.3 保留与清理的既有路由

- **保留**：`/api/workspaces/{id}/mcp-servers*`（含 `/discover`、`/pinned-tools`）、`/api/agents/{id}/mcp-servers*`（智能体分配共享服务器）、`/api/daemon/tasks/{taskId}/capability-audit`、`/api/daemon/tasks/{taskId}/custom-mcp/{serverId}/credentials`。
- **清理**：移除 `transport == "builtin"` 相关的特判与 `builtin_mcp_catalog` 字段；工作区设置不再展示工作区级能力边界策略页面。

---

## 7. 前端页面与交互设计

### 7.1 工作区设置（`packages/views/settings/`）

1. **移除「能力边界策略」Tab**：
   - 从 `settings-page.tsx` 的侧栏导航与 `use-settings-search-index.ts` 搜索索引中移除 `capability-policies` 条目；
   - 删除不再使用的工作区级 `capability-policies-tab.tsx`（将其中的 YAML 校验编辑器与审计表格组件重构抽离为智能体专属组件复用，避免冗余代码）。
2. **精简「工作区设置 → MCP 服务器」（`mcp-tab.tsx`）**：
   - 删除之前临时增加的「平台内置能力服务」区块；
   - 保持清爽的「共享服务器」列表：管理员点击「添加服务器」→ 选择 `Streamable HTTP` → 填写名称（如 `data-annotation` / `asset-catalog`）和 URL / Header → 添加后点击盾牌图标「发现并钉选工具」，即可看到全中文能力说明和 JSON Schema 并勾选批准。

### 7.2 智能体详情 → 能力 → MCP（`packages/views/agents/components/tabs/mcp-config-tab.tsx`）

- **移走**之前硬嵌在底部的 `<AgentCapabilityPolicy />`；
- **完整保留现有「工作区 MCP Server」分配区**（「从工作区添加」下拉菜单、单服务器 `Switch` 开关、移除按钮）；
- **新增策略状态联动提示**（当该智能体启用了「严格能力边界」时）：
  - 在「工作区 MCP Server」标题旁展示简洁徽标：**「已启用严格能力边界」** + 按钮 **「前往设置能力边界 →」**（点击直接切换至当前智能体的 `设置 → 能力边界策略` Tab）；
  - 在每条已分配的共享服务器行上，展示该服务器在当前生效策略中的工具放行数量（如 `策略已放行 7/7 个工具` 或 `未在边界策略中勾选`）；
  - 在「由 Multica 管理（私有 MCP）」和「从运行时继承」区块顶部给出单行提示：严格能力边界模式下，仅已分配且经边界策略放行的共享 HTTP MCP 服务器生效。

### 7.3 智能体详情 → 设置 → 能力边界策略（新增独立 Tab）

- 在 `packages/views/agents/components/agent-overview-pane.tsx` 的 `SETTINGS_TABS` 中新增一项：
  ```ts
  { id: "capability_policy", labelKey: "capability_policy" } // 位于 runtime_config 之后、general 之前
  ```
- 仅对支持能力边界的运行时（`runtime?.provider === "native"`）展示，或对非 native 运行时展示清晰说明。
- 页面内部采用 3 个清晰的子页签（全部采用中文及 5 套语言包 `en` / `zh-Hans` / `fr` / `ko` / `ja`，严格遵守 `i18next/no-literal-string` 零硬编码规范）：
  1. **能力边界配置（可视化模式）**：
     - 顶部模式切换卡片：`标准模式` / `严格能力边界` + 可选项目范围选择器；
     - 通用基础工具提示条：展示 `read_attachment`、`inspect_zip_attachment`、`list_workspace_members` 及其中文说明（标注“免声明，所有智能体默认可用”）；
     - **已分配的共享 MCP 服务器能力勾选列表**：
       - 数据直接来自当前智能体在「能力 → MCP」中已分配的共享 HTTP 服务器；
       - 如果当前智能体尚未分配任何共享 MCP 服务器，展示引导空状态和 **「去『能力 → MCP』从工作区添加」** 跳转按钮；
       - 对已分配且启用的每台服务器，展示服务器名、传输类型、中文工具说明、风险徽标（只读/写入/计算）、全选/清空按钮、单工具勾选框与 `调用上限` 数字输入；
       - 若某已分配服务器处于禁用状态（`enabled = false`），以灰色置灰显示并提示「已在『能力 → MCP』中停用」；
       - 若某已分配服务器在工作区尚未钉选批准任何工具，提示管理员先在「工作区设置 → MCP 服务器」中发现并批准工具；
     - 底部展示当前强制生效的安全护栏标签（禁用 Shell、禁用文件写入、禁用未审批外部 MCP、禁用通用 API 请求、禁止审核与直写）以及 **「保存并生成新版本」** 按钮。
  2. **策略源码与版本（高级 YAML/JSON）**：
     - 上半部分：当前智能体的 YAML/JSON 源码编辑器（支持一键从当前激活版本加载、上传 `.yaml`/`.yml`/`.json` 文件、点击「校验」展示行列号级校验结果、点击「发布并启用」创建并激活新版本）；
     - 下半部分：该智能体专属的不可变版本列表（`v1`、`v2`...、来源标记 `可视化`/`YAML`/`JSON`、SHA-256 摘要、当前生效徽标、一键切换启用、加载到编辑器、弃用）。
  3. **调用审计日志（当前智能体专属）**：
     - 按状态、服务器名、工具名筛选 + 刷新按钮；
     - 表格展示当前智能体的每一次工具调用记录：时间、服务器、工具名、执行结果徽标、策略版本、耗时、错误码与脱敏参数摘要。

### 7.4 Zod Schema 与 API 兼容性

- 所有新增/修改的 API 响应在 `packages/core/annotations/schemas.ts` 中通过 Zod + `parseWithFallback` 解析，缺失字段提供安全默认值，未知枚举使用 `.catch(...)` 降级，严禁 `as T` 强转。
- 当智能体在「能力 → MCP」中添加/启停/移除共享服务器时，自动失效（invalidate）当前智能体的能力边界工作区查询缓存，保证切到「设置 → 能力边界策略」立刻看到最新分配状态。

---

## 8. 实施阶段与验收清单

### 阶段 1：数据库与后端核心改造
1. 新增迁移 `690`–`692`（`agent_capability_policy_version` 及 2 个 `CONCURRENTLY` 索引），更新 `server/cmd/migrate/main.go` 与 sqlc 查询并执行 `sqlc generate`。
2. 实现标准 Streamable HTTP MCP 服务端点 `server/internal/handler/mcp_domain_servers.go`：
   - `POST /mcp/annotation`（7 个中文标注工具）；
   - `POST /mcp/assets`（4 个去 `multica_` 中文资产工具）；
   - 双阶段鉴权（发现态 + 运行时任务令牌/租约校验态）。
3. 改造 Daemon 与任务派发链路：
   - 更新 `server/internal/daemon/remote_mcp_broker.go`：向受信任本平台 MCP 路由自动注入任务上下文头（禁止向第三方外网主机注入）；
   - 更新 `server/internal/daemon/harness_platform.go` & `harness_backend.go`：通用只读基础工具重命名为 `read_attachment` / `inspect_zip_attachment` / `list_workspace_members`（全中文说明），严格模式下平台底座仅暴露通用只读工具，领域工具全部经由外挂共享 MCP + `RemoteMCPBroker` 执行；
   - 清理之前添加的 `transport == "builtin"` 逻辑与 `builtin_mcp_catalog`。
4. 实现智能体级能力边界策略 Handler 与路由（`GET/PUT /api/agents/{id}/capability-policy*`、`GET /api/agents/{id}/capability-audit`），校验引用服务器必须已在 `agent_mcp_server` 分配且启用。
5. 补全 Go 单元测试与集成测试（`go vet` + `go test -race`）。

### 阶段 2：前端与国际化改造
1. 更新 `packages/core/annotations/{types,schemas,queries}.ts`、`packages/core/api/client.ts` 与 `packages/core/workspace/mutations.ts`。
2. 清理工作区设置：移除工作区「能力边界策略」Tab 及 `mcp-tab.tsx` 内置能力目录。
3. 改造 `packages/views/agents/components/tabs/mcp-config-tab.tsx`（复用现有分配入口 + 增加边界状态徽标与快捷跳转）。
4. 新增智能体「设置 → 能力边界策略」独立 Tab 及完整三子页签组件（可视化配置 / 源码与版本 / 专属审计日志）。
5. 同步更新 5 套语言包（`en` / `zh-Hans` / `fr` / `ko` / `ja`），确保零硬编码字符串与中文文案专业准确。
6. 运行 `pnpm typecheck`、ESLint、Vitest 全量相关测试套件。

### 阶段 3：`23000` 端口重新部署与端到端验证
1. 重新构建 `backend`、`frontend` Docker 镜像并更新宿主机 `multica-daemon-harness.service`，健康检查通过后按规范清理被替换旧镜像与过期构建缓存。
2. 在 `23000` 端口工作区实测以下完整闭环：
   - 在 **工作区设置 → MCP 服务器** 以 Streamable HTTP 添加 `data-annotation` 与 `asset-catalog`，点击「发现并钉选工具」，确认工具名无 `multica` 且全部为中文说明，完成审批钉选；
   - 在 **智能体 A（数据标注专员）**：
     - 在 **能力 → MCP** 从工作区添加并启用 `data-annotation` 与 `asset-catalog`；
     - 在 **设置 → 能力边界策略** 切换为严格能力边界，可视化勾选标注和资产工具并保存生成 `v1`，切到源码页确认自动生成中文 YAML，查看审计页就绪；
   - 在 **智能体 B（资产检索助手）**：
     - 仅在 **能力 → MCP** 分配 `asset-catalog`；
     - 在 **设置 → 能力边界策略** 仅勾选 `asset_search` / `asset_get`，验证两个智能体的策略版本、允许工具与审计日志完全独立隔离；
   - 发起一次实际对话/任务调用，确认通用基础工具免声明可用、已放行外挂工具经 Broker 正常执行并写入该智能体专属审计日志、未放行工具被 Broker 拦截。

---

## 9. 已确认决策记录

1. **外挂容器剥离（已选方案 A）**：新增独立无状态轻量容器 `mcp-tools`（`server/cmd/mcp-tools`），不连数据库，通过主后端 API 执行，对外提供 `/mcp/annotation` 与 `/mcp/assets`；
2. **通用基础工具命名（已同意）**：免声明的 3 个通用只读工具统一去 `multica_` 前缀，命名为 `read_attachment`、`inspect_zip_attachment`、`list_workspace_members`（全中文说明）；
3. **智能体页面结构（已同意）**：移除工作区「能力边界策略」Tab；在智能体详情的 **「设置 → 能力边界策略」** 新增独立 Tab，并与 **「能力 → MCP」** 之间提供双向快捷跳转按钮。
