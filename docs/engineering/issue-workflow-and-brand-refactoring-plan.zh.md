# 工单协同闭环优化与全链路去品牌自研化重构规划

> 日期：2026-12-17  
> 状态：已确认，执行中  
> 产品定位：**AIModel** — 工单流转驱动的多智能体协同平台  
> 目标：  
> 1. 彻底打通「严格能力边界（`strict_allowlist`）+ 工单（Issue）驱动小队协作」闭环，解决 `YANG-24` 等工单无法读正文/评/改状态与无法展示人工确认卡的问题；  
> 2. 开展全链路去品牌自研化重构，使**前端页面、品牌视觉、通知/错误文案、系统提示词、MCP 工具名与工具调用输出**中完全不出现 `Multica`、`DeepSeek Harness`、`multica_*`、`DSH_*` 等第三方/上游字眼，全面统一为 **AIModel**；  
> 3. 精简设置中心（17 Tab → 7 核心模块），隐藏非核心 SaaS 营销页与冗余设置项。

---

## 一、现状诊断与问题清单

### 1.1 工单协同与能力边界冲突（以 `YANG-24` 为例）

| 断层位置 | 当前表现 | 根因 |
| --- | --- | --- |
| 工单读写能力缺失 | 智能体报“无议题 GET、评论 GET/POST、状态 PUT 工具，无法推进” | `strict_allowlist` 正确禁用了全局越权工具 `multica_request` 和 `shell`，但平台未给工单任务提供“仅限当前工单（`task.IssueID`）”的最小协同原语 |
| 工单提示词自相矛盾 | 模型不断提示需要 `Multica MCP GET /api/issues/{id}` 或用 `shell` 读技能 | `server/internal/daemon/harness_prompt.go` 和 `execenv/native_context.go` 仍硬编码了 `standard` 模式下的 `multica_request`、`shell` 与过时的 `multica_*` 工具名 |
| 工单页无人工确认卡 | 在工单上传 `135.zip` 后，即使发起导入/标注提案，人类在工单页也看不到确认按钮 | `annotation_task` 表无 `issue_id` 字段；前端确认卡组件 `packages/views/chat/components/chat-proposals.tsx` 仅挂载在聊天页，未接入工单详情页 |

### 1.2 上游品牌残留排查结果（实测代码扫描）

经全仓库扫描，第三方/上游字眼主要集中在以下 **4 个对外暴露面**：

1. **前端页面与多语言文案**
   - `packages/views/locales/{zh-Hans,en,fr,ko,ja}/*.json`：每个语言约 100+ 处 `Multica`、`DeepSeek Harness`、`Multica Desktop`、`Multica Bot`、`multica login`、`multica.plugin.json`。
   - `apps/web/app/layout.tsx`、`apps/web/public/`、`packages/ui/components/common/`：页面 `<title>`、`meta description`、Favicon、Manifest、Logo SVG。
   - 独立/营销/登录/绑定页：`/login`、`/join`、`/invite`、`/onboarding`、`/about`、`/homepage`、`/download`、`/changelog`、`/privacy`、`/licensing`、飞书/钉钉/企微/Slack/Telegram 绑定页。
   - 运行时管理页：`packages/views/runtimes/` 与 `agents/` 中展示的 `DeepSeek Harness`、`Multica Harness`。
2. **工具名与工具调用输出（最容易露馅的地方）**
   - 内置平台 MCP Server 名为 `"multica"`（`server/internal/daemon/harness_platform.go:318`），导致所有内置工具调用名显示为 `mcp__multica__read_attachment`、`mcp__multica__list_workspace_members`、`mcp__multica__multica_request`！
   - 标准模式内置工具仍带 `multica_` 前缀：`multica_request`、`multica_download_attachment`、`multica_upload_artifact`、`multica_search_assets` 等。
   - 审计日志与能力面板中的 `ServerName` 硬编码为 `"multica-builtin"`。
   - 前端对话/工单执行轨迹直接显示原始内部工具名（如 `mcp__custom_annotation_25d36568__annotation_get_spec`）。
3. **智能体提示词与运行时错误消息**
   - `server/pkg/agent/harness.go:178-406`：10+ 处直接返回 `"DeepSeek Harness execution failed"`、`"DeepSeek Harness model request rejected..."` 到前端错误详情气泡。
   - `server/pkg/harness/config.go`、`server/internal/daemon/harness_backend.go`：报错提及 `DeepSeek Harness`、`Multica runtime package`。
   - `server/internal/daemon/execenv/native_context.go`、`harness_prompt.go`、`prompt.go`：系统 Prompt 含 `# Multica DeepSeek Harness`、`Use the DeepSeek Harness tools and Multica MCP`、`recorded by Multica`，导致大模型回复时自然说出 `Multica`。
4. **服务端对外元信息与运维展示**
   - 邮件模板（发件人 `noreply@multica.ai`、验证码/邀请邮件正文中的 `Multica`）、默认引导助手名（`Multica Helper`）、Host Daemon 注册名（`Multica Harness` / `multica-harness`）、Cookie 前缀展示等。

---

## 二、分层重构策略：哪些必须彻底替换，哪些隔离在内部

为避免“盲目全局文本替换破坏编译与底层运行时二进制协议”，重构严格按 **4 层** 划分边界：

| 层级 | 范围 | 处理策略 | 原因 |
| --- | --- | --- | --- |
| **L1：用户可见产品层** | 页面文案、标题、Logo、Favicon、登录/邀请/绑定页、邮件通知、运行时展示名、错误提示、CLI 帮助与日志 | **100% 彻底重构，零残留** | 用户直接看到的产品界面 |
| **L2：智能体与工具输出层** | MCP Server 名、工具名、Tool Schema、系统 Prompt/Brief、审计 `server_name`、运行错误文案、工具调用卡片展示 | **100% 彻底重构，零残留** | 决定对话/工单输出与模型自述是否露馅 |
| **L3：品牌配置抽象层** | 新增统一品牌配置模块（前端 `packages/core/brand/` + 后端 `server/pkg/brand/`） | **集中配置化（单一事实源）** | 产品名称、简称、Slogan、默认邮箱、Logo 集中一处定义，后续改名只需改一处 |
| **L4：底层内部实现层** | 底层封装的 `@deepseek-ai/dsh` 进程握手协议字段（`initialized.ServerInfo.Name`）、Go module 路径、npm `@multica/*` 内部包名、历史 SQL 迁移文件名 | **保持内部隔离，对外不可见** | 底层 runtime 二进制握手协议不能擅改；源码内部包名用户与模型完全不可见，强改风险高收益低（如后续需要开源/交付源码，再作为独立阶段处理） |

---

## 三、总体实施规划（分 4 个里程碑）

---

### Milestone 1：工单协同闭环（解决 `YANG-24` 阻塞，P0）

**核心原则**：将「当前工单协同」与「领域业务能力」解耦。不重新放开全局 `multica_request`，而是为**工单任务（`task.IssueID != ""`）**自动注入一组**作用域硬锁死在当前 `task.IssueID`** 的平台协同工具。

#### 1.1 新增 4 个当前工单作用域通用平台工具
- 仅在 `task.IssueID != ""` 时由内置平台 MCP 自动暴露（聊天会话中不暴露）；
- 所有工具**不接受任意 `issue_id` 参数**，由 Daemon 强制绑定当前任务的 `task.IssueID`，且全部记入 `capability_broker_audit`：
  1. `issue_get_current`：读取当前工单标题、正文、状态、优先级、项目、父工单摘要、**附件清单（含 `attachment_id`、文件名、大小、MIME）**。
  2. `issue_list_comments`：读取当前工单评论线程（含 `comment_id`、`parent_id`、作者、时间、附件引用）。
  3. `issue_post_comment`：仅向当前工单追加评论（支持 `parent_id` 回复触发评论，校验 `parent_id` 必须属于当前工单）。
  4. `issue_update_status`：仅修改当前工单的 `status` 字段，且后端强制限制状态白名单为 **`in_progress` / `blocked` / `in_review`**（禁止改指派人、删工单、越权改其他字段或直接置 `done`）。

#### 1.2 Layer-4 后端中间件精准放行（`server/internal/middleware/task_policy_guard.go`）
- 当任务处于 `strict_allowlist` 且关联了 `task.IssueID` 时，仅对该 `task.IssueID` 精确放行：
  - `GET /api/issues/{task.IssueID}`
  - `GET /api/issues/{task.IssueID}/comments`
  - `POST /api/issues/{task.IssueID}/comments`
  - `PUT /api/issues/{task.IssueID}`（且后端 handler 校验在 strict 模式下只允许变更 `status` 且在受控状态集合内）
- 跨工单请求一律 `403`。

#### 1.3 工单与严格模式提示词重构（`harness_prompt.go`、`execenv/native_context.go`）
- 彻底删除写死的旧工具名（`multica_inspect_zip_attachment`、`multica_list_members`、`multica_search_assets`）与硬编码的标注提示；
- 按 `strict_allowlist` vs `standard` 分别生成一致的指引：
  - 严格模式 + 工单任务：明确指导使用 `issue_get_current`、`issue_list_comments`、`issue_post_comment`、`issue_update_status` 以及本智能体已授权的业务 MCP 工具，不再要求调用 `multica_request` 或 `shell`。

---

### Milestone 2：工单内「人工确认卡」与小队闭环（P1）

让在工单（如 `YANG-24`）里上传 `135.zip` 发起“导入数据集”和“发布标注任务”提案，与在聊天页一样顺滑：

1. **数据库与后端**：
   - 新增迁移为 `annotation_task` 增加可空列 `issue_id UUID` + 独立 `CONCURRENTLY` 索引；
   - `annotation_propose_asset_import` 与 `annotation_propose_task` 在工单任务下自动写入 `issue_id = task.IssueID`；
   - 补齐 `GET /api/asset-import-proposals?issue_id=...` 和 `GET /api/annotation-tasks?issue_id=...&status=proposed` 查询能力。
2. **前端工单详情页集成**：
   - 将 `packages/views/chat/components/chat-proposals.tsx` 抽为通用 `ProposalCards` 组件（支持 `chatSessionId` 或 `issueId`）；
   - 挂载到工单详情页正文与评论区之间，人类在 `YANG-24` 页面直接点击“确认导入数据集” / “确认发布标注任务”，并可在确认后触发后续执行。
3. **小队队长扩展预留**：
   - 策略 Schema 预留可选字段 `issue_scope: current_only | squad_children`（默认 `current_only`），便于后续为“模型训练小队队长”开启严格边界时支持查看/拆分子工单与记录小队活动。

---

### Milestone 3：工具调用与智能体输出全链路去品牌重构（L2）

确保任何对话气泡、工单评论、思考过程、工具调用卡片、错误详情、审计日志中 **零 `multica` / `deepseek-harness` 残留**：

1. **内置平台 MCP Server 与工具名统一中性化**：
   - `harness_platform.go` 内置 MCP Server 标识从 `"multica"` 改为 **`"platform"`**（工具完整名变为 `mcp__platform__read_attachment`、`mcp__platform__issue_get_current` 等）；
   - 审计日志 `ServerName` 从 `"multica-builtin"` 改为 **`"platform"`**；
   - `standard` 模式内置工具统一改名（保留短周期内部映射兼容历史消息，但 `tools/list` 对外只暴露新名）：
     - `multica_request` → `workspace_api_request`
     - `multica_download_attachment` → `download_attachment`
     - `multica_upload_artifact` → `upload_artifact`
     - `multica_search_assets` / `multica_get_asset` / `multica_list_asset_versions` / `multica_get_asset_lineage` → `asset_search` / `asset_get` / `asset_list_versions` / `asset_get_lineage`
2. **前端工具调用展示美化**：
   - 在聊天/工单的执行步骤组件中解析 `mcp__platform__<tool>` 与 `mcp__custom_<server>_<hash>__<tool>`，对用户统一显示可读名称（例如 `平台 · 读取当前工单`、`annotation · 获取标注规范`），彻底隐藏底层 `mcp__custom_*` 拼接前缀与哈希。
3. **运行时错误文案 & 系统提示词彻底去品牌**：
   - 重写 `server/pkg/agent/harness.go`、`server/pkg/harness/config.go`、`server/internal/daemon/harness_backend.go` 中的全部用户可见错误文案：`DeepSeek Harness ...` → `智能体运行时 ...`（中英双语/统一错误码）；
   - 重写 `server/internal/daemon/execenv/native_context.go`、`harness_prompt.go`、`prompt.go`、`execenv/*.go` 中所有面向模型的 Prompt，用统一自研产品名（或中性“本平台 / 工作空间”）替代 `Multica` 和 `DeepSeek Harness`。
4. **自动化防回归守卫**：
   - 新增后端单元测试与前端静态检查脚本（`scripts/check-brand-leak.sh`），自动扫描 `tools/list` 输出、Prompt 构造输出、用户可见错误表、以及前端 locale 文件，一旦重新引入 `multica` 或 `deepseek-harness` 字眼立即测试失败。

---

### Milestone 4：前端页面、品牌视觉与服务端外显信息重构（L1 + L3）

1. **建立单一品牌配置源（Single Source of Truth）**：
   - 前端新增 `packages/core/brand/index.ts`（定义 `BRAND_NAME`、`BRAND_SHORT_NAME`、`BRAND_RUNTIME_NAME`、`BRAND_BOT_NAME`、`BRAND_SUPPORT_EMAIL` 等，并作为 i18n 插值变量注入）；
   - 后端新增 `server/pkg/brand/brand.go`（支持通过环境变量覆盖默认产品名、发件人、默认助手名）。
2. **多语言文案全面替换**：
   - 清理 `packages/views/locales/{zh-Hans,en,fr,ko,ja}/*.json` 中全部 `Multica`、`DeepSeek Harness`、`Multica Desktop`、`Multica Bot`、`multica login` 等文案；
   - 运行时界面中的 Provider 名称 `DeepSeek Harness` 统一替换为自研引擎名称（如 `内置智能体引擎` / `<品牌名> Engine`）。
3. **品牌视觉与页面元信息**：
   - 替换 `apps/web/app/layout.tsx`（页面标题、Meta、OpenGraph）、`apps/web/public/manifest.webmanifest`、Favicon 与导航栏/登录页 Logo SVG；
   - 清理或隐藏对外不适用/含上游宣传信息的营销页（`/homepage`、`/about`、`/changelog`、`/download`、`/contact-sales`、`/licensing`、`/privacy`），登录后默认直达工作区，未登录直达简洁自研登录页。
4. **服务端邮件/通知与宿主机 Daemon 展示名**：
   - 邮件模板与默认发件人去 `Multica` 化；
   - 更新宿主机 Daemon 配置中的 `runtime_name`（从 `Multica Harness` 改为自研运行时名），同步更新 `deploy/harness` 配置与线上实例。

---

## 四、实施顺序与风险控制

| 阶段 | 交付物 | 预计改动范围 | 验收标准 |
| --- | --- | --- | --- |
| **Phase 1（M1 + M2）** | 工单作用域 4 工具 + Layer-4 鉴权 + 提示词修复 + 工单页人工确认卡 | `server/` + `packages/views/issues/` + `packages/views/chat/` | `YANG-24` 可由数据与标注工程师直接读取正文/附件、检视 `135.zip`、在工单下回复评论/改状态，并在工单页弹出确认卡完成导入与标注任务发布 |
| **Phase 2（M3）** | MCP Server/工具名去 `multica` + 错误文案/Prompt 去 `DeepSeek Harness` + 工具调用卡片美化 + 泄露检测测试 | `server/internal/daemon/` + `server/pkg/agent/` + `packages/views/` | 对话、工单、审计日志、错误弹窗中 **0 处** 出现 `multica`、`deepseek`、`harness` |
| **Phase 3（M4）** | 统一品牌配置模块 + 5 语言文案全量替换 + Logo/标题/登录页/邮件/Daemon 展示名重构 + 23000 端口部署 | `packages/core/` + `packages/ui/` + `packages/views/` + `apps/web/` + `server/` | 浏览全部页面（登录、工作区、对话、工单、资产、标注、智能体、运行时、设置）均为统一自研产品品牌，通过防泄露扫描脚本 |

---

## 五、已确认的品牌与精简决策

1. **新产品品牌体系（AIModel）**：
   - 产品名称：**AIModel**
   - 内置智能体引擎名称：**AIModel 智能引擎**（英文 `AIModel Engine`）
   - 默认内置引导助手：**AIModel 助手**（英文 `AIModel Assistant`）
   - 内置平台 MCP 服务标识：`platform`（彻底替代 `multica` / `multica-builtin`）
   - 默认邮件发件名 / 域名：`AIModel <noreply@aimodel.local>`（支持环境变量 `BRAND_SUPPORT_EMAIL` 覆盖）
   - 视觉 Logo & Favicon：采用简洁现代的自研几何 SVG 标识（AIModel 节点协同徽标）
2. **上游官网营销页处理**：访问 `/` 未登录直跳 `/login`、已登录直达工作区，移除/屏蔽上游 SaaS 营销外链与宣传文案。
3. **工单状态白名单**：严格模式下 `issue_update_status` 仅允许当前工单流转至 `in_progress` / `blocked` / `in_review`（`done` 由人工或小队队长确认）。
4. **设置中心精简（17 Tab → 7 核心模块）**：
   - 保留核心：**工作区基础**（精简为名称/工单前缀/全局上下文）、**成员与权限**、**模型配置**、**工单状态**、**自动唤醒**、**标签**、**自定义属性**、**MCP 工具服务**，并将个人资料 + 偏好设置（仅留语言/主题/时区）+ 必要通知合并为精简的**个人设置**。
   - 默认隐藏（保留后端无损可恢复）：API Token、快捷键设置页、快捷操作、代码仓库、IM 渠道、计费、插件、Connected Apps。
5. **内部实现隔离（L4）**：保持 `@multica/*`、Go module 与底层 `@deepseek-ai/dsh` 进程握手协议内部隔离，确保零破坏性回归，同时保障全部用户与模型可见面 100% 干净。
