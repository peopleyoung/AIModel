# AIModel 资产管理工单流转重设计架构与交互设计文档

- **文档状态**：实施级设计定稿（D1–D5 已由所有者确认，用于指导 M1–M3 开发、代码审查与验收）
- **日期**：2026-12-24
- **基准代码**：分支 `feat/builtin-annotation-assets-v2` @ `5823247c5`（数据库最新迁移 `729_training_artifact_upload_expiry_idx`）
- **交互原型基线**：`aimodel-assets-redesign-prototype-v1.html`（已评审通过）
- **交付文档路径**：`docs/engineering/asset-management-workflow-redesign-plan.zh.md`
- **参考规范**：`AGENTS.md`、`docs/engineering/model-training-agent-plan.zh.md`

> 本文档严格区分 **【当前现状】**（已对照当前工作树真实源码核实）与 **【提议新增 / 提议扩展】**（本方案拟在 M1–M3 落地的新契约与代码改造），不修改任何业务代码、数据库迁移或运行环境。

---

## 1. 背景、目标、核心定位与已确认决策（D1–D5）

### 1.1 背景与核心定位

当前 AIModel 平台已完成资产目录（`asset` / `asset_version` / `asset_file` / `asset_location` / `asset_relation`）、内置 2D 标注工作台（`annotation_spec` / `annotation_task`）、数据处理异步作业（`dataset_processing_job`）以及新版跨机 GPU 训练服务（`training_job` / `training_worker`）四大能力建设。但在前端工作流层面仍存在明显割裂：

1. **交互割裂与认知过载（当前现状）**：
   - `/assets` 列表页（`packages/views/assets/assets-page.tsx`）头部并列 3 个独立导入/处理弹窗（`VideoExtractDialog`、`DatasetMergeDialog`、`AssetQuickImportDialog`），筛选区包含 **11 个查询参数**（`search`、`kind`、`publication`、`format`、`framework`、`taskType`、`verification`、`review`、`projectId`、`tag`、`sort`），且列表项完全无法感知某资产当前是否已有工单在推进、处于何种状态、由哪位智能体负责；
   - `/assets/[id]` 详情页（`packages/views/assets/asset-detail.tsx`）平铺了元数据、版本列表、来源位置、单跳上游关系、版本汇总、标注入口、数据集导出、**旧版 `AssetTrainingPanel` 与新版 `DatasetTrainingDialog` 并存的双训练面**以及文件浏览器，全资产视图目录下累计散落 **16 处 `<Dialog>` / `<AlertDialog>` 定义**；
   - `/issues/[id]` 工单详情页（`packages/views/issues/components/issue-detail.tsx`）仅有交互式待确认提案区 `<ChatProposals>`，缺少稳定的“输入资产 / 产出资产”台账导航卡，从工单跳回资产产物链路断裂。
2. **核心定位确立**：
   - **工单（Issue）是唯一的多智能体协作与执行驱动中枢**：所有跨角色任务交接、状态流转、父子阶段屏障唤醒（`parent_issue_id` + `stage` + `child_done`）、人工提案确认（`ChatProposals`）与审计留证全部围绕工单展开；
   - **资产管理（Assets）是工单流转产物台账 + 统一协作工单发起入口**：负责呈现数据集与模型的版本快照、流转状态、上下游血缘脉络、文件/指标预览，并作为人工一键“基于此资产发起下游协作工单”的统一入口。

### 1.2 硬约束与长期架构原则

1. **零新增页面路由、零新增侧边栏导航项**：
   - 全部前端改造**原地落在既有 3 个页面**内，Web（`apps/web/app/[workspaceSlug]/(dashboard)/`）与 Desktop（`apps/desktop/src/renderer/src/routes.tsx`）路由表保持零新增、零重命名：
     - `/assets`（资产列表页）
     - `/assets/[id]`（资产详情页，完整兼容 `?version={versionId}`）
     - `/issues/[id]`（工单详情页）
2. **多角色智能体能力配置与策略生效流程严格一致（长期架构原则）**：
   - 不同角色智能体（数据与标注智能体、模型训练智能体、以及 Phase 2 规划的模型评估智能体、模型转换智能体等）**必须共用同一套可视化能力边界配置、Schema v2 `strict_allowlist` 策略编译与版本化发布流程**（见 `server/pkg/agentpolicy/catalog.go` `ComposeAgentPolicyYAML` 与 `server/internal/middleware/task_policy_guard.go` `TaskPolicyGuard`）；
   - 严禁因角色差异引入私有配置入口、硬编码角色特例分支或重复别名 MCP 服务；所有领域能力统一通过共享 HTTP MCP 服务注册、发现、固定（pin）并由任务开始时冻结的能力策略快照生效。

### 1.3 已确认决策定稿表（D1–D5）

| 编号 | 决策主题 | 已确认结论 | 落地约束 |
| --- | --- | --- | --- |
| **D1** | 资产详情主动作定位 | 唯一主动作聚焦 **「发起协作工单」**，驱动多智能体协作；人工快捷直通（数据处理 / 标注工作台 / 新版 GPU 训练 / 预标注）收纳进页头 **「更多」** 菜单，不占主视野 | 页头主操作区固定为：`[发起协作工单]` + `[动态次动作]` + `[技术详情]` + `[更多 ▾]` |
| **D2** | 资产列表双视图 | `/assets` 提供 **清单视图（默认）** + **按工单状态分组的流转视图**，严格对齐当前工作区工单状态目录 | 6 个标准流转列：`未关联工单`、`待规划 / 待办`、`进行中`、`审核中`、`已阻塞`、`已完成`（自定义状态按 `issue_status.category` 自动归列） |
| **D3** | 工单流转与阶段编排模式 | 从资产发起协作工单支持创建独立工单（`todo` 立即唤醒 / `backlog` 先停放），并可选挂载为某父工单子工单及设置 1-based `stage` | 严格复用现有 `issue.parent_issue_id`、`issue.stage`（迁移 `123`）、`issue_child_event`（迁移 `558`）与 `child_done` 唤醒（迁移 `555`） |
| **D4** | 旧版训练面处置 | 资产详情页直接移除冗余的旧版 `AssetTrainingPanel` 前端展示，消除双训练面 | 仅移除前端组件挂载；底层 `asset_training_run`、`asset_training_approval`、`asset_evaluation` 表、REST 路由与 `packages/core/api/asset-training*` 保持兼容不删除 |
| **D5** | 工单详情对称闭环 | `/issues/[id]` 右侧属性栏新增轻量 **「关联资产卡」**（输入资产 + 产出资产），形成资产 ↔ 工单双向闭环 | 与正文下方既有 `<ChatProposals>` 职责严格解耦，不重复、互不替代 |

### 1.4 改造前后复杂度收敛指标

| 评估维度 | 当前现状（源码实测） | 改造目标（M1–M3 完成后） | 收敛效果 |
| --- | --- | --- | --- |
| `/assets` 默认可见筛选控件 | 11 项（4 主筛选 + 7 次筛选全需点击「应用筛选」提交） | **4 项默认筛选**（搜索 / 工单状态 / 负责智能体 / 排序）+ 折叠「更多筛选」 | 主视野筛选减少 **63.6%**，即选即筛 |
| `/assets` 页头导入/操作入口 | 3 个并列弹窗按钮（抽帧 + 合并 + 快速导入） | **1 个统一「导入资产」3-Tab 弹窗** + 双视图分段切换器 | 页头操作噪音收敛为单入口 |
| `packages/views/assets/` 弹窗定义分布 | **16 处** `<Dialog>` / `<AlertDialog>` 分散在 10 个文件，详情页直接暴露 10+ 按钮 | 详情页主视野仅留 **1 主动作 + 1 动态次动作**；草稿文件入口 3 合 1；旧版训练 3 弹窗移除；其余按需挂载在「更多」菜单 | 详情页常驻按钮数下降 > **70%** |
| 资产详情训练入口 | 双训练面并存（`AssetTrainingPanel` + `DatasetTrainingDialog`） | **单入口**：主推协作工单训练模板 +「更多」内保留新版 `DatasetTrainingDialog` 直通 | **彻底消除双训练面** |
| 资产 ↔ 工单双向可见性 | 列表无工单状态；详情仅展示 `locations` 原始 UUID；工单页无资产索引卡 | 列表直显活跃工单与智能体；详情顶置流转脉络条 + 统一流转记录 Tab；工单页新增「关联资产卡」 | 跨页跳转步数 4+ 步 → **1 步直达** |

---

## 2. 页面信息架构与交互规范

本章所有布局、交互与状态规则严格对齐已评审通过的可交互原型 `aimodel-assets-redesign-prototype-v1.html`，同时遵循 `AGENTS.md` 中的 UI Copy 与 Web/Desktop 共享包边界规范（业务页面留在 `packages/views/`，通过 `NavigationAdapter` 与 `<AppLink>` 路由，不引入 `next/*` 或 `react-router-dom`）。

### 2.1 `/assets` 资产列表页

#### 2.1.1 顶栏与类型 Tab
- **页头**：标题「资产管理」、右侧操作区为：
  1. 双视图分段切换器：`清单视图`（`view=table`，默认） | `工单流转视图`（`view=flow`）；
  2. 唯一主按钮：`+ 导入资产`（打开统一 3-Tab 导入弹窗）。
- **类型 Tab**（切换 `kind` 参数，零新路由）：`全部` | `数据集 (dataset)` | `模型 (model)`，各 Tab 展示当前工作区对应计数（由列表接口或轻量计数返回，筛选时平滑更新）。
- **后台作业提示条**：保留 `<DataProcessingJobsBanner />`，仅在当前工作区存在 `queued` / `running` 数据处理作业时显示，无活跃作业时不占高度。

#### 2.1.2 筛选条与 URL 参数向下兼容
- **默认 4 筛选**（一行排布，变更即更新 URL 并触发查询，搜索框 300ms 防抖）：
  1. **搜索框**（`search`）：支持匹配资产名称、说明，以及后端扩展匹配的关联工单编号（如 `YANG-31`）与工单标题；
  2. **工单状态**（`issueStatus` / `hasLinkedIssue`）：全部 / 未关联工单（`hasLinkedIssue=false`） / 7 个内置工单状态（`backlog`、`todo`、`in_progress`、`in_review`、`blocked`、`done`、`cancelled`） + 当前工作区启用中的自定义状态（由 `useIssueStatuses(wsId)` 动态加载）；
  3. **负责智能体 / 成员**（`assigneeId`）：当前工作区智能体与成员下拉（空值=全部）；
  4. **排序**（`sort`）：`updated_desc`（最近更新，默认） / `name_asc`（名称升序）。
- **折叠「更多筛选」抽屉/面板**（默认收起，带激活条件数徽标）：
  - 资产就绪态快捷筛选（草稿 / 已发布 / 已审核可训练，映射至 `publication` + `verification` + `review`）；
  - 原始三状态精筛：`publication`（`published` / `draft` / `all` / `archived`）、`verification`、`review`；
  - 技术元数据筛选：`format`、`framework`、`taskType`、`projectId`、`tag`；
  - 当检测到旧书签 URL 携带任意折叠筛选参数（如 `?framework=yolo&review=approved`）时，自动展开「更多筛选」面板或高亮已激活筛选计数，确保**零静默丢失**。
- **URL 查询参数完整兼容表**：
  - **【当前现状保留】**：`search`、`kind`、`publication`、`format`、`framework`、`taskType`、`verification`、`review`、`projectId`、`tag`、`sort`、`cursor`（共 12 个参数，含义不变）；
  - **【提议新增】**：`view`（`table` | `flow`，缺省 `table`）、`issueId`、`issueStatus`、`issueStatusCategory`、`assigneeId`、`hasLinkedIssue`（`true` | `false`）。
  - 注意：在默认视图下为避免新导入草稿资产“不可见”的既有痛点，UI 默认 `publication` 策略调整为 `all`（显示未归档的全部草稿与已发布资产；后端 API 缺省值仍保持 `published` 以兼容既有 MCP/客户端调用，由前端列表默认显式传 `publication=all`，除非用户选择了「已归档」或特定发布态）。

#### 2.1.3 清单视图（默认 `view=table`）
表格列定义（共 6 列，响应式支持窄屏折叠次要列）：

| 列 | 内容 | 交互 |
| --- | --- | --- |
| **资产 / 版本 / 核心摘要** | 资产名称 + 当前版本标签（`v2`）+ 类型徽标（`数据集`/`模型`）；次行展示核心摘要（数据集：样本数 + 类别数；模型：格式 + 最新关键指标如 `mAP@50`） | 点击名称进入 `/assets/{id}?version={versionId}` |
| **当前关联工单与流转状态** | 主展示活跃工单 Chip（`YANG-31` + 工单状态徽标），若关联多张工单显示 `+N 工单`；无关联工单时显示灰色「未关联工单」徽标 | 点击工单 Chip 直达 `/issues/{issueId}` |
| **当前负责智能体** | 主展示工单的负责智能体/成员头像与名称；无工单或未指派显示 `—` | 只读展示 |
| **资产就绪态** | 单一业务就绪态徽标（见 2.2.1 映射表） | Hover Tooltip 显示三套原始治理态 |
| **更新** | 资产相对/本地化更新时间 | — |
| **流转操作** | 行尾轻量按钮 `发起协作工单`（已归档资产置灰隐藏） | 打开「发起协作工单」弹窗并预填该资产与版本 |

#### 2.1.4 按工单状态分组的流转视图（`view=flow`，D2）

当前工作区工单状态表 `issue_status`（迁移 `332`、`469`、`492`、`494`）拥有 **7 个不可归档的内置状态键**与 **4 个生命周期大类（`category`）**：

| 生命周期大类 (`issue_status.category`) | 内置状态键 (`key`) | 流转视图归属列 | 说明 |
| --- | --- | --- | --- |
| 无关联工单 | `none`（无主工单） | **列 1：未关联工单** | 刚入库或独立管理的资产，卡片提供 `+ 协作工单` 快捷入口 |
| `unstarted` | `backlog`、`todo`、及该大类自定义状态 | **列 2：待规划 / 待办** | 合并未开工停放与排队状态，卡片内标注具体状态名与色点 |
| `started`（进行中） | `in_progress`、及非审核/非阻塞的 `started` 自定义状态 | **列 3：进行中** | 正在由智能体或成员执行处理/标注/训练 |
| `started`（审核中） | `in_review` | **列 4：审核中** | 智能体已交付产物，等待人类审核确认 |
| `started`（已阻塞） | `blocked` | **列 5：已阻塞** | 依赖缺失或异常，需人工介入解除 |
| `done` | `done`、及该大类自定义状态 | **列 6：已完成** | 工单验收完成，产物可作为下游新协作的输入 |
| `closed` | `cancelled`、及该大类自定义状态 | 默认折叠于「已取消」角标/筛选（不占主 6 列宽）；用户显式筛选 `issueStatus=cancelled` 或 `issueStatusCategory=closed` 时动态追加显示 **第 7 列：已取消** | 避免废弃工单挤占主协作看板宽度 |

- **空列规则**：6 个主列始终按固定顺序展示，无资产时显示轻量空态文案「暂无资产」，保持列位置肌肉记忆稳定。
- **列内排序规则**：对已加载入当前看板窗口的资产，各列内部按 `primary_issue.updated_at DESC`（若无工单按 `asset.updated_at DESC`）降序排列，保证最新动态浮在顶部。
- **分页窗口边界与 UX 提示（重要）**：
  - 现有 `ListAssets` 分页按 `asset.updated_at DESC` 排序（且工单状态推进不触发 `TouchAsset`）；流转视图默认单页请求 `limit=60`（底部支持「加载更多」追加下一页）并在前端按 `linked_issue_summary.primary_issue` 确定性分桶；
  - 当工作区资产总数 > 60 时，排在当前窗口之后的较早资产若产生 `blocked` / `in_review` 工单，不会自动出现在未筛选的首页看板中；因此流转视图顶部/页脚固定展示一行轻量提示：「当前看板按资产更新时间加载前 N 项；如需查看全量已阻塞/审核中资产，请点击顶部工单状态筛选或加载更多」；
  - 当用户显式选中任一工单状态筛选（如 `blocked`、`in_review`）时，查询直接下推至后端按 `primary_issue` 精确全库分页（见 3.1 节），消除跨页盲区；如后续大工作区存在全局跨状态活跃度看板诉求，可在 Phase 2 扩展 `sort=workflow_updated_desc`。

#### 2.1.5 统一「导入资产」3-Tab 弹窗
替代原 `/assets` 页头 3 个分散弹窗按钮，内部包含 3 个 Tab：
1. **图片 / ZIP 数据集**：复用 `AssetQuickImportDialog` 数据集上传/ZIP 解包主流程；
2. **模型权重（`.onnx` / `.pt`）**：复用 `AssetQuickImportDialog` 模型分片上传流程（支持最大存储上限提示与 SHA-256 校验）；
3. **视频抽帧生成数据集**：复用 `VideoExtractDialog`（受控本地路径 / 已上传视频 + 帧率/间隔参数），创建 `extract_frames` 异步作业并给出进度链接。
- **可选自动发布**：在「图片 / ZIP 数据集」与「模型权重」Tab 提供勾选框「导入完成后自动发布为可用版本」（仅当当前用户为工作区 `owner` / `admin` 时默认勾选且可用；普通成员隐藏并提示需管理员发布，严格遵守 `server/internal/handler/asset.go:45` 权限边界）。
- 原页头的「合并数据集」（`DatasetMergeDialog`）收编至：数据集详情页「更多 → 人工数据处理」及「发起协作工单 → 数据处理」模板中，不再占据列表页顶栏。

---

### 2.2 `/assets/[id]` 资产详情页

#### 2.2.1 简洁页头与单一业务就绪态映射表
- **左侧信息区**：
  - 面包屑：`← 资产列表` / 类型徽标 / 资产名称 / **版本下拉选择器**（完整同步 `?version={versionId}` URL 查询参数与 Desktop `AssetDetailPage` 窗口标题）/ **单一业务就绪态徽标**；
  - 次行：当前版本 `source_summary` 单行摘要 + 当前主活跃工单 Chip（如有，点击直达 `/issues/[id]`）。
- **单一业务就绪态确定性映射表**（由前端纯函数 `deriveAssetReadiness(asset, version)` 计算，确保零歧义、零隐藏失败态）：

| 优先级 | 判定条件（原始后端字段） | 单一就绪态枚举 | 中文展示文案 | 视觉语义 | 说明 |
| --- | --- | --- | --- | --- | --- |
| 1 | `asset.archivedAt !== null` | `archived` | 已归档 | 中性灰 | 归档态最高优先级，禁用写入与发起新协作 |
| 2 | `version.verificationStatus === "failed"` | `verification_failed` | 核验失败 | 红色警示 | 绝不隐藏字节核验失败，需查看技术抽屉排障 |
| 3 | `version.reviewStatus === "rejected"` | `review_rejected` | 审核未通过 | 红色警示 | 人工审核驳回，需新建版本或重新标注 |
| 4 | `version.publicationStatus === "draft"` | `draft` | 草稿 | 中性灰 | 可继续添加文件、编辑声明或由管理员发布 |
| 5 | `version.publicationStatus === "published"` 且 `version.verificationStatus === "verified"` 且 `version.reviewStatus === "approved"` | `approved` | 数据集：`已审核可训练`<br>模型：`已审核可用` | 绿色成功 | 满足训练/预标注最高准入门槛 |
| 6 | `version.publicationStatus === "published"` 且其他组合（如 `verification=pending` 或 `review=pending/unknown`） | `published` | 已发布 | 蓝色正常 | 已封版可读；若数据集 `verification=verified` 且 `review≠approved`，Hover 提示“待人工审核后可用于模型训练” |

> 所有三套原始治理字段（`publication_status`、`verification_status`、`review_status`）均完整保留于右侧「技术与审计详情」抽屉与徽标 Hover Tooltip 中，排查审计零丢失。

#### 2.2.2 页头动作区（D1 & D4）
从左到右最多 **4 个控件**（归档资产仅保留「技术详情」）：
1. **唯一主动作**：`发起协作工单`（Primary Button，打开协作工单弹窗）；
2. **动态次动作**（按当前版本状态与资产类型三选一）：
   - 草稿态（`publicationStatus === "draft"`）且当前用户为管理员 → `发布版本`（复用 `AlertDialog` 确认）；非管理员不展示；
   - 已发布数据集（`datasetExport.available === true`）→ `导出 ZIP`（打开 4 格式 `coco`/`voc`/`yolo`/`yolo_seg` 导出弹窗）；
   - 已发布模型（存在 `role="weights"` 托管文件）→ `下载权重`（优先 `.onnx`，其次 `.pt`，调用既有能力令牌下载 `POST .../download`）；
3. **辅助按钮**：`技术详情`（打开右侧「技术与审计详情」抽屉 `Sheet`）；
4. **「更多 ▾」下拉菜单**：
   - 分组 1「人工快捷直通」（保留原有人工作业通道，不占主版面）：
     - 数据集（已发布且已核验）：`人工数据处理`（内含增强 `DatasetAugmentDialog` / 清洗 `DatasetCleanDialog` / 合并 `DatasetMergeDialog` 子菜单或统一 Tab 弹窗）、`进入 2D 标注工作台`（复用 `AssetAnnotationDialog`）、`人工发起 GPU 模型训练`（复用新版 `DatasetTrainingDialog`）；
     - 模型（已发布且已核验）：`用此模型预标注`（跳转或打开目标标注任务的预标注配置）；
   - 分组 2「资产管理」：`编辑基本信息 / 草稿声明`（`AssetFormDialog`）、`新建版本`（`AssetFormDialog newVersion`）、`版本与技术审计详情`、`归档`（仅管理员，危险红色）。
- **明确移除（D4）**：彻底移除 `packages/views/assets/asset-detail.tsx` 中对旧版 `<AssetTrainingPanel />` 的导入与渲染。

#### 2.2.3 「发起协作工单」弹窗规范（D1 & D3）
- **顶部绑定条**：只读展示即将绑定的资产名称、类型徽标、当前版本标签，注明“创建时将原子写入 `asset_location(kind=issue)`”。
- **步骤 1：选择流转目标（按资产类型智能推荐）**：
  - **数据集推荐模板**：
    1. `process`：数据处理（增强 / 清洗 / 抽帧 / 合并）
    2. `annotate`：数据标注与审核（2D 标注规范配置、预标注与人工复核封版）
    3. `train`：GPU 模型训练（基于已审核数据集发起 YOLO 检测/分割训练；若当前数据集尚非 `approved`，在表单内展示轻量前置提示但不强制阻塞创建，允许先建 `backlog` 工单或由智能体协助先完成审核）
    4. `custom`：自定义协作工单
  - **模型推荐模板**：
    1. `eval`：模型评估（Phase 2 评估智能体就绪前标明“需工作区配置对应评估智能体或指派人工”）
    2. `convert`：模型转换（ONNX / TensorRT / RKNN 导出与校验，Phase 2 转换智能体就绪前同上）
    3. `preannotate`：模型推理预标注（使用本模型对目标数据集发起预标注）
    4. `custom`：自定义协作工单
- **步骤 2：指派负责智能体 / 团队 / 成员**：
  - 统一列出当前工作区可用智能体（`agents`）、小队（`squads`）与成员（`members`），**不做按角色写死或私有分支**；
  - 默认推荐匹配逻辑：纯基于工作区已激活智能体的能力策略元数据（例如绑定了 `annotation`/`data-processing` MCP 工具的活跃智能体优先匹配 `process`/`annotate`/`preannotate`，绑定了 `training` MCP 工具的活跃智能体优先匹配 `train`）；若未匹配到则默认回落为“当前发起人（人工）”或“暂不指派”，用户随时可手动改选。
- **步骤 3：初始工单状态（精确对齐后端唤醒语义）**：
  - `todo`（默认，**立即唤醒**）：提交后进入 `IssueService.Create` → `maybeEnqueueOnAssign`，若所选智能体/小队在线就绪则立即入队执行；
  - `backlog`（**先停放不唤醒**）：严格遵循 `server/internal/service/issue_trigger.go:107` 固定停放语义（`backlog` 永远不会自动触发智能体执行，适合挂到后续阶段等待前置工单完成）。
  - 表单底部复用 `POST /api/issues/preview-trigger` 实时提示“创建后将立即启动 XX 智能体”或“已停放于待规划，暂不启动”。
- **步骤 4：标题与协作说明**：自动填充模板标题（可自由编辑）与结构化说明输入框（后端同步附加只读资产上下文引用，避免智能体盲找 ID）。
- **步骤 5（可选，默认折叠）：挂载父工单与 Stage 阶段屏障（D3）**：
  - 勾选「挂载为父工单子任务」后展开：
    - 父工单选择器（调用 `GET /api/issues/search` 搜索当前工作区未归档父工单）；
    - Stage 阶段序号输入框（可选正整数 `>= 1`，对应 `issue.stage`，留空表示 `NULL` 非分阶段子工单）；
  - 展示一行明确说明：子工单在父工单下按 `stage` 分组推进，当前最小未完成阶段的所有子工单到达终态（`done`/`cancelled`）时，将自动触发既有 `issue_child_event` 触发器与 `child_done` 系统唤醒规则通知父工单负责人。

#### 2.2.4 顶置「流转脉络条」
位于页头下方、主 Tab 上方，横向滚动展示围绕当前资产版本的跨智能体流转链：
- **节点（`LineageNode`）**：显示资产类型徽标、版本标签、资产简称、当前查看高亮框（`current`）；点击非当前节点直达 `/assets/{nodeAssetId}?version={nodeVersionId}`。
- **边（`LineageEdge`）**：连接相邻上下游节点的箭头上方显示关联工单 Pill（如 `YANG-31 · 已完成`，点击直达 `/issues/{issueId}`），下方显示动作短标签（如 `derived_from / YOLO 训练`、`fine_tuned_from / 微调`、`converted_from / 模型转换`、`evaluation / 盲测评估`）。
- **遍历边界与截断保护**：
  - 默认以当前查看版本为中心，向上游与下游各遍历最多 **3 跳**（单次请求最大允许 5 跳），总节点数硬上限 **12 个**（按最短跳数 BFS 优先保留邻近节点，再按更新时间倒序）；
  - 严格防环：遍历过程维护已访问 `version_id` 集合，遇环路直接剪枝不死循环；
  - 截断提示：当 `truncated_upstream=true` 或 `truncated_downstream=true` 时，在链条最左/最右端渲染提示胶囊（如 `上游还有更多历史版本`），点击最近邻节点即可继续以该节点为中心向远端浏览。
- **未来扩展节点占位策略**：
  - 当资产无下游评估/转换记录时，**不渲染虚假模拟数据**；仅在已发布模型且链条尾部无后续节点时，提供一个轻量虚线动作卡「+ 发起下游协作（评估 / 转换 / 预标注）」，点击直接打开「发起协作工单」弹窗；
  - 当 Phase 2 接入真实 `evaluation_job` 或 `conversion_job`（含 `backlog` 态规划工单）后，服务端返回真实 `node_kind="planned_asset"` 或 `evaluation` 边，前端自动以虚线规划态或实线已完成态渲染，零组件改造。

#### 2.2.5 双主 Tab 结构
1. **Tab 1：`文件与预览`**（默认激活）：
   - **模型核心评估指标卡**（仅 `kind === "model"` 时置顶展示）：展示 4 张高价值 KPI 卡片（如 `mAP@50`、`mAP@50-95`、`Recall`、`Precision` / 主权重大小与 `infer-runner` 就绪状态），数据来源于 `workflow.latest_evaluation.metrics` 与 `version.metadata.metrics` 合并，点击“查看完整评估上下文”打开右侧「技术与审计详情」抽屉；
   - **草稿 3 合 1「添加文件」弹窗**：仅在 `publicationStatus === "draft"` 且未归档时，于文件区右上角显示 `+ 添加文件` 按钮，打开 3-Tab 弹窗统一收纳原分散并列的 3 个导入入口：
     - Tab A：`本地文件上传`（复用 `AssetUploadDialog`）
     - Tab B：`ZIP 压缩包导入`（复用 `AssetZipImportDialog`）
     - Tab C：`从工单 / 会话附件导入`（复用 `AssetAttachmentImportDialog`）
   - **文件浏览与预览**：复用 `AssetFileBrowser` 的缩略图网格 / 清单视图与单文件预览抽屉，默认主视图隐藏 `sha256`、`verification_status`、`managed` 等底层字段，在单文件预览抽屉中以默认折叠的 `<details>` 区域提供展开查看。
2. **Tab 2：`关联工单与流转记录`**：
   - 顶部提供筛选胶囊（`全部` / `关联工单` / `作业与提案`）与快捷按钮 `+ 发起下游协作工单`；
   - 统一时间线列表展示该资产关联的所有工单（编号、标题、实时状态徽标、父工单与 Stage 徽标、负责智能体、方向标记[作为输入 / 作为产出]、更新时间）以及穿透聚合的作业记录（导入提案、数据处理作业、标注任务、GPU 训练作业、未来评估/转换作业）；
   - 点击任意工单号或卡片尾部「进入工单详情 →」直达 `/issues/[id]`。

#### 2.2.6 右侧「技术与审计详情」抽屉（`Sheet`）
点击页头「技术详情」或「更多 → 版本与技术审计详情」打开，完整承接所有从主界面下沉的工程与审计信息（零字段丢失）：
1. **三套原始治理状态**：`publication_status`、`verification_status`、`review_status`（带原始枚举值与解释）；
2. **完整性与存储收据**：`asset_id`、`version_id`、`revision`、`manifest_digest`、`verified_at`、`published_at`、`files_managed`、文件角色与字节分布摘要（复用 `AssetVersionSummary` 数据）；
3. **版本历史列表**：带分页加载更多（`listAssetVersions`），支持直接切换查看任意历史版本；
4. **声明元数据与完整评估上下文**：`format`、`framework`、`task_type`、`input_size`、`sample_count`、`classes`、`split`、`base_model`、`evaluation_context`，以及 `asset_evaluation` 表的 `split`、`protocol`、`code_sha256`、`environment_sha256`、`device`、`context_digest`；
5. **原始来源位置（`locations`）与血缘关系（`relations`）**：完整保留 `source_reference_exists === false` 缺失告警展示。

---

### 2.3 `/issues/[id]` 工单详情页（D5 对称闭环）

- **挂载位置**：`packages/views/issues/components/issue-detail.tsx` 右侧属性栏（`sidebarContent`）中，位于 `<WakeupsSection>` / `<PullRequestsSection>` 之后、`<DeliverablesSection>` 之前（在 `variant="peek"` 无侧栏模式下，可在正文底部以紧凑单行链接条展示关联资产计数与快捷跳转）。
- **展示结构（「关联资产卡」）**：
  - 标题行：`关联资产` + 数量徽标（总去重数）；
  - 分组 1 **输入资产（Inputs）**：列出本工单消费的数据集/模型卡片（类型徽标、资产名、版本标签、单一就绪态徽标、来源标签如“发起绑定”/“训练输入”/“标注源”）；点击卡片直达 `/assets/{assetId}?version={versionId}`；
  - 分组 2 **产出资产（Outputs）**：列出本工单产出的新数据集/新模型卡片（来源标签如“训练产出”/“标注发布”/“数据处理产出”/“导入产出”）；点击卡片直达 `/assets/{assetId}?version={versionId}`；
  - **空态策略**：当输入与产出均为空时，渲染极简一行提示「暂无关联资产」（不抢占工单属性栏空间）。
- **与现有 `<ChatProposals>` 的清晰职责边界**：

| 维度 | 现有 `<ChatProposals>`（正文区下方） | 新增「关联资产卡」（右侧属性栏） |
| --- | --- | --- |
| **核心职责** | **过程控制与人工审批门控**：展示智能体提交的待确认提案与运行中作业，提供「确认 / 忽略 / 取消」操作按钮 | **稳定台账索引与双向导航**：聚合展示本工单全生命周期关联的输入资产与最终产出资产版本 |
| **数据源** | 实时提案/作业表（`asset_import_proposal`、`annotation_task`、`dataset_processing_job`、`training_job`） | 聚合端点 `GET /api/issues/{id}/assets`（合并 `asset_location` + 四类任务表输入/产出列） |
| **生命周期** | 提案确认、作业结束后退居历史或折叠 | 始终稳定留存，便于验收、复盘及点击产物继续发起下一轮下游协作工单 |
| **重复关系** | 不展示直接通过「发起协作工单」绑定的纯输入资产 | 不提供提案确认/取消按钮，完全不替代 `<ChatProposals>` |

---

## 3. 后端 API 契约、聚合逻辑与数据库索引设计

本章所有端点设计与索引核查均以当前工作树真实代码（`server/cmd/server/router.go`、`server/internal/handler/asset.go`、`server/internal/service/asset.go`、`server/internal/service/issue.go`、`server/migrations/001..729`）为基线。

### 3.1 `GET /api/workspaces/{id}/assets`【提议扩展现有端点】

- **当前现状**（`server/internal/handler/asset.go:88-129`、`server/internal/service/asset.go:599-629`、`server/cmd/server/router.go:1765-1874`）：
  - 路由位于 `RequireWorkspaceMemberFromURL(queries, "id")` 成员组，**当前尚未挂载 `middleware.TaskPolicyGuard(queries)`**（`TaskPolicyGuard` 目前仅挂载于 `router.go:2137-2139`），导致 `asset.go:107-122` 中 `TaskCapabilityPolicyFromContext` 实际恒返回 `ok=false`；
  - 仅允许 13 个查询参数：`search`、`kind`、`publication`、`format`、`framework`、`task_type`、`verification`、`review`、`project_id`、`tag`、`sort`、`cursor`、`limit`；
  - `AssetRecord` 仅返回 `{ "asset": ..., "version": ... }`，不含任何工单信息；`AssetListResponse.AppliedFilters` 在 Go 侧为结构体 `AssetFilters`（`server/internal/service/asset.go:130-146`，全 `string` 字段带 `omitempty` tag），JSON 序列化后为全字符串对象（旧版 Desktop `AssetListResponseSchema` 严格校验 `z.record(z.string(), z.string())`，见 `packages/core/api/asset-schemas.ts:95`）。
- **提议新增可选查询参数**（加入白名单、纳入 `AssetFilters`、`applied_filters` 与游标 `assetScope(...)`）：
  - `issue_id`（UUID 或工作区工单号如 `YANG-31`）：筛选与指定工单存在关联的资产（命中任一关联工单）；
  - `issue_status`（`none` 或工作区有效状态 key，如 `in_progress`、`blocked` 或自定义状态 key）：按资产唯一主展示工单（`primary_issue`）状态筛选（`none` 等价于无关联工单）；
  - `issue_status_category`（`none` | `unstarted` | `started` | `done` | `closed`）：按唯一主展示工单（`primary_issue`）生命周期大类筛选；
  - `assignee_id`（UUID）：按唯一主展示工单（`primary_issue`）负责人（智能体/小队/成员 UUID）筛选；
  - `has_linked_issue`（字符串 `"true"` | `"false"`）：筛选是否关联任意现存工单。
  - 同时扩展 `search` 匹配：除 `asset.name || ' ' || asset.description` 外，在主分页 SQL 中通过 `EXISTS` 关联 `workspace.issue_prefix` 匹配任意关联工单的编号（`PREFIX-NUM`，如 `YANG-31`）与标题（`i.title`）。
  - **旧版 Desktop 严格字符串兼容约束**：保持 `AssetListResponse.AppliedFilters` 为结构体 `AssetFilters`（`server/internal/service/asset.go:130-146`）不变，全部 5 个新增字段均定义为 `string`（含 `HasLinkedIssue` 仅取 `"" | "true" | "false"`）并添加 `omitempty` JSON tag（如 `` `json:"has_linked_issue,omitempty"` ``），确保空值省略、非空值为纯字符串，严禁写入 JSON 布尔值或 `null`，与旧版 Desktop `z.record(z.string(), z.string())` 100% 兼容、不降级为空列表。
- **Layer-4 安全与策略隔离（M1 强制加固）**：
  1. 在 `server/cmd/server/router.go` 的 `/api/workspaces/{id}/assets` 子路由组挂载 `middleware.TaskPolicyGuard(queries)`（紧随 `RequireWorkspaceMemberFromURL` 之后），使 `asset.go:107-122` 对 `strict_allowlist` 的 `kind`/`project_id` 边界真正生效（对人类会话与非严格智能体零影响，对持有 `/api/workspaces/*/assets` 白名单的 `/mcp/assets` 工具零回归）；
  2. 在 `ListAssets` 检测到非人类机器/智能体调用（`r.Header.Get("X-Actor-Source") == "task_token"` 或 `isMachineCredentialActor(r)` 或 `actor == "agent"`）时：
     - 拒绝传入 5 个新增工单/负责人筛选参数，返回 `403 Forbidden`；
     - 响应中**严格省略 `linked_issue_summary`**（不装配、不序列化），且 `search` 仅匹配资产自身 `name`/`description`（不关联工单表），防止 `mat_` 任务令牌借资产列表跨工单越权窥探标题、状态或负责人信息；
  3. 人类成员未传新参数时响应向下兼容。
- **响应扩展字段 `linked_issue_summary`**（追加在每个 `AssetRecord` 上，旧字段零变更）：

```json
{
  "items": [
    {
      "asset": {
        "id": "01948b10-0000-7000-8000-000000000001",
        "workspace_id": "01948b00-0000-7000-8000-000000000001",
        "kind": "dataset",
        "name": "PCB 表面缺陷标注数据集",
        "description": "产线 2 号机台焊盘与表面缺陷标注数据集",
        "project_id": null,
        "owner_id": "01948b00-0000-7000-8000-000000000010",
        "tags": ["pcb", "qc"],
        "archived_at": null,
        "created_at": "2026-12-23T09:00:00Z",
        "updated_at": "2026-12-24T05:25:00Z"
      },
      "version": {
        "id": "01948b10-0000-7000-8000-000000000002",
        "workspace_id": "01948b00-0000-7000-8000-000000000001",
        "asset_id": "01948b10-0000-7000-8000-000000000001",
        "label": "v2",
        "revision": 3,
        "publication_status": "published",
        "verification_status": "verified",
        "review_status": "approved",
        "metadata": {
          "format": "coco",
          "task_type": "detection",
          "sample_count": 1140,
          "classes": ["solder_defect", "scratch", "foreign_object"]
        },
        "source_summary": "经 YANG-25 人工复核封版",
        "manifest_digest": "8f41c09b0000000000000000000000000000000000000000000000000000e2a9",
        "verified_at": "2026-12-24T02:12:00Z",
        "created_at": "2026-12-24T02:00:00Z",
        "published_at": "2026-12-24T02:12:00Z",
        "files_managed": true
      },
      "linked_issue_summary": {
        "total_linked_issues": 2,
        "active_issue_count": 1,
        "primary_issue": {
          "id": "01948b20-0000-7000-8000-000000000031",
          "identifier": "YANG-31",
          "title": "基于 PCB 缺陷数据集 v2 训练 YOLOv8s 检测模型",
          "status": "in_progress",
          "status_category": "started",
          "status_name": "进行中",
          "status_color": "#f59e0b",
          "assignee_type": "agent",
          "assignee_id": "01948b00-0000-7000-8000-000000000099",
          "assignee_name": "模型训练智能体",
          "parent_issue_id": "01948b20-0000-7000-8000-000000000020",
          "parent_identifier": "YANG-20",
          "stage": 2,
          "relation_role": "input",
          "updated_at": "2026-12-24T05:25:00Z"
        }
      }
    }
  ],
  "next_cursor": "",
  "applied_filters": {
    "publication": "all",
    "sort": "updated_desc"
  }
}
```

#### 主展示活跃工单（`primary_issue`）确定性选取规则
单个资产可能同时关联多张历史与活跃工单。先按 `workspace_id` 汇总该资产关联的所有现存工单——注：`issue` 表采用物理硬删除（`server/internal/handler/issue.go:4464`，无 `deleted_at` 列），因此所有分支均以 `INNER JOIN issue i ON i.workspace_id = $1 AND i.id = link.issue_id` 自然剔除已删除工单的悬空 `reference_id`。来源去重合并覆盖 **5 张表、8 条有索引分支**：
- `asset_location`：`kind = 'issue' AND reference_id IS NOT NULL`（按 `asset_id`，覆盖发起协作工单、数据处理输入、以及 M1 产出回写）；
- `training_job`：`dataset_asset_id`、`base_model_asset_id`、`output_asset_id`（均要求 `issue_id IS NOT NULL`）；
- `dataset_processing_job`：`result_asset_id`、`target_asset_id`（均要求 `issue_id IS NOT NULL`）；
- `annotation_task`：`asset_id`（要求 `issue_id IS NOT NULL`）；
- `asset_import_proposal`：`result_asset_id`（要求 `issue_id IS NOT NULL`；注：`ConfirmAssetImportProposal` 当前始终通过 `Register` 新建资产，尚未写入 `target_asset_id`，故列表聚合暂不查询 `target_asset_id`，避免无谓索引与空分支扫描）。

合并后通过 `LEFT JOIN issue_status` 解析每个工单的 `(status, category)`，再按以下 **确定性权重** 降序选取唯一主展示工单：

| 优先级权重 | 匹配规则（`issue.status` / `issue_status.category`） | 说明 |
| --- | --- | --- |
| **100** | `status = 'blocked'` | 阻塞异常最优先暴露，促成人工介入 |
| **90** | `status = 'in_review'` | 待人工审核次优先 |
| **80** | `status = 'in_progress'` | 正在执行的活跃工单 |
| **75** | 其他 `category = 'started'` 的工作区自定义状态 | 自定义进行中状态不丢失优先级 |
| **60** | `status = 'todo'` | 已入队待办 |
| **55** | 其他 `category = 'unstarted'` 的工作区自定义状态 | 自定义待办状态 |
| **50** | `status = 'backlog'` | 停放待规划 |
| **30** | `status = 'done'` 或 `category = 'done'` 自定义状态 | 已完成（优先于已取消） |
| **10** | `status = 'cancelled'` 或 `category = 'closed'` 自定义状态 | 已取消/关闭兜底 |

- **同权重决胜键**：`issue.updated_at DESC, issue.id DESC`；
- **无关联工单时**：`total_linked_issues = 0`、`active_issue_count = 0`、`primary_issue = null`。
- **防 N+1 批量装配与三类精确筛选 SQL 语义**：
  1. **无工单维度筛选（默认路径）**：先执行原有键集分页 SQL 取出本页 ≤ `limit` 条 `asset_id`（默认 20，上限 100），再通过 **1 条批量 SQL**（`WHERE workspace_id = $1 AND asset_id = ANY($2::uuid[])` 经上述 8 条索引分支 `UNION ALL` 后 `INNER JOIN issue` 与 `LEFT JOIN issue_status`）一次性加载整页工单摘要并在 Go 内存归并；
  2. **存在性筛选（`issue_id`、`search`、`has_linked_issue`、`issue_status=none`、`issue_status_category=none`）**：
     - `issue_id` 与 `search`（命中该资产关联的任意工单，其中 `search` 在主分页 SQL 内联 `workspace.issue_prefix` 匹配 `lower(w.issue_prefix || '-' || i.number::text)` 与 `i.title`）：使用 `EXISTS (...)`；
     - `has_linked_issue=true`：使用 `EXISTS (...)`；
     - `has_linked_issue=false`、`issue_status=none`、`issue_status_category=none`：使用 `NOT EXISTS (...)`；
  3. **主展示工单属性筛选（非 `none` 的 `issue_status`、`issue_status_category`、以及 `assignee_id`）**：
     - **严禁**先在子表按状态过滤再关联资产（否则同时关联 `in_progress` 主工单与 `done` 历史工单的资产会被错误选入 `issue_status=done`，与卡片主徽标矛盾）；
     - 必须在 CTE 中先按 8 条索引分支 `UNION ALL` → `INNER JOIN issue` → `LEFT JOIN issue_status` 计算每条 `(asset_id, issue_id)` 权重，再通过 `SELECT DISTINCT ON (asset_id) ... ORDER BY asset_id, weight DESC, updated_at DESC, issue_id DESC` 算出每个有工单资产的唯一 `primary_issue`，最后在 CTE 外层应用 `primary_issue.status = $...` / `primary_issue.status_category = $...` / `primary_issue.assignee_id = $...` 过滤并与 `asset`/`asset_version` 做键集分页。

---

### 3.2 `GET /api/workspaces/{id}/assets/{assetId}/workflow`【提议新增聚合端点】

为资产详情页的「流转脉络条」、「关联工单与流转记录 Tab」与「模型核心指标卡」提供一次聚合读取，替代前端分别轮询 6–7 个异构接口。

- **路由位置与 Layer-4 安全隔离**：
  - 挂载在 `server/cmd/server/router.go` `/api/workspaces/{id}/assets` 路由组下（已由 `RequireWorkspaceMemberFromURL` + M1 新增挂载的 `TaskPolicyGuard` 双重守护）；
  - 本端点定位为人类前端 UI BFF 聚合视图（智能体通过 34 个 MCP 工具按能力边界读取领域数据），Handler 入口强制执行 **`handler.RequireHumanActor`**（拒绝 `X-Actor-Source == "task_token"`、机器凭据与 `agent` 角色，返回 `403 Forbidden`）；
  - 纵深防御：同步将 `"workflow"` 与 `"collaboration-issues"` 加入 `server/pkg/agentpolicy/policy.go:616` `AllowsRouteForTask` 的 `case "assets":` 永久禁止段列表，确保 `TaskPolicyGuard` 在中间件层即 fail-closed 拦截任何 `mat_` 任务令牌请求。
- **查询参数**：
  - `version_id`（可选 UUID）：默认取该资产最新版本；
  - `lineage_depth`（可选整数，默认 `3`，范围 `1..5`）：上下游各自最大遍历跳数；
  - `activity_limit`（可选整数，默认 `50`，范围 `1..100`）：流转记录最大返回条数。
- **聚合数据源与常数次 SQL 策略（严禁 N+1）**：
  1. **SQL 1（资产与目标版本校验）**：`GetAsset` + 目标 `AssetVersion`（1 次）；
  2. **SQL 2（双向受限血缘图）**：基于 `asset_relation` 使用 PostgreSQL `WITH RECURSIVE` 执行上下游双向 BFS：
     - **上游分支**：因 `asset_relation`（迁移 `605`）无 `source_asset_id` 列且既有 `asset_relation_parent` 第二前导列为 `asset_id`（第 2 跳起无 `asset_id` 将导致工作区全扫描），故走 3.5.2 节新增索引 `idx_asset_relation_version_source (workspace_id, version_id, source_version_id)` 实现每一跳 Index-Only Scan；
     - **下游分支**：`r.source_version_id = cur.version_id` → 取 `r.version_id`，走 3.5.2 节新增索引 `idx_asset_relation_source_version (workspace_id, source_version_id, version_id)`；
     - 防环条件：`NOT (next_version_id = ANY(path))`；
     - 深度限制：`depth < $lineage_depth`（查询时多探 1 层 `depth <= $lineage_depth + 1` 用于精确判定 `truncated_upstream` / `truncated_downstream`），总节点数上限 12（超过后截断并置位对应截断标志）；
     - 批量 `JOIN asset_version` 与 `asset` 获取节点元数据；
  3. **SQL 3（工单与作业双向聚合）**：一次性查询与当前 `asset_id`（及血缘图涉及的 `version_id` 集合，用于标注边上的 `edge_issue`）相关的 `asset_location(kind='issue')`、`asset_import_proposal`、`annotation_task`、`dataset_processing_job`、`training_job`，并批量 `INNER JOIN issue`、`LEFT JOIN issue_status`、`agent`/`user`/`squad` 解析状态与负责人名称：
     - 对于数据处理作业的**输入侧覆盖**：通过 M1 在人类 REST 与 MCP 共用的 `createDataJobRecord`（`server/internal/handler/data_processing.go:222`）落盘的 `asset_location(kind='issue', description='input:data_processing')` 与 `dataset_processing_job.issue_id` 关联（并集 `result_asset_id` / `target_asset_id`），确保源数据集与预标注模型的详情页 `/workflow` 均完整展现参与过的 `augment`/`clean`/`merge`/`model_preannotate` 作业（注：M1 上线前历史存量数据处理作业如未补写 `asset_location`，则仅在 `result_asset_id`/`target_asset_id` 侧可见，文档透明声明该存量边界）；
  4. **SQL 4（评估记录）**：批量查询目标模型版本的 `asset_evaluation`（走 3.5.2 节新增索引 `idx_asset_evaluation_model_version`），取最新 1 条作为 `latest_evaluation`，并附带最近最多 10 条摘要数组作为 `evaluations` 返回给技术抽屉展示（如模型历史评估超过 10 条，技术抽屉可按需点击「查看全部」复用既有端点 `GET /api/workspaces/{id}/assets/{assetId}/versions/{versionId}/evaluations`）；
  5. **SQL 5（关键审计补充）**：按需查询该版本最近 `asset_audit`（上限 20 条，仅展示发布/归档等里程碑事件，不淹没业务流转记录）。
- **响应 JSON 契约示例**：

```json
{
  "asset_id": "01948b10-0000-7000-8000-000000000001",
  "version_id": "01948b10-0000-7000-8000-000000000002",
  "lineage": {
    "max_depth": 3,
    "truncated_upstream": false,
    "truncated_downstream": false,
    "nodes": [
      {
        "asset_id": "01948b05-0000-7000-8000-000000000001",
        "version_id": "01948b05-0000-7000-8000-000000000002",
        "asset_name": "PCB 产线巡检抽帧原图",
        "version_label": "v1",
        "kind": "dataset",
        "node_kind": "asset_version",
        "readiness": "published",
        "is_current": false,
        "depth": -1
      },
      {
        "asset_id": "01948b10-0000-7000-8000-000000000001",
        "version_id": "01948b10-0000-7000-8000-000000000002",
        "asset_name": "PCB 表面缺陷标注数据集",
        "version_label": "v2",
        "kind": "dataset",
        "node_kind": "asset_version",
        "readiness": "approved",
        "is_current": true,
        "depth": 0
      },
      {
        "asset_id": "01948b30-0000-7000-8000-000000000001",
        "version_id": "01948b30-0000-7000-8000-000000000002",
        "asset_name": "PCB 缺陷检测 YOLOv8s",
        "version_label": "v1",
        "kind": "model",
        "node_kind": "asset_version",
        "readiness": "approved",
        "is_current": false,
        "depth": 1
      }
    ],
    "edges": [
      {
        "source_version_id": "01948b05-0000-7000-8000-000000000002",
        "target_version_id": "01948b10-0000-7000-8000-000000000002",
        "relation_kind": "derived_from",
        "action_kind": "annotation",
        "issue_id": "01948b20-0000-7000-8000-000000000025",
        "issue_identifier": "YANG-25",
        "issue_status": "done",
        "issue_status_category": "done"
      },
      {
        "source_version_id": "01948b10-0000-7000-8000-000000000002",
        "target_version_id": "01948b30-0000-7000-8000-000000000002",
        "relation_kind": "derived_from",
        "action_kind": "training",
        "issue_id": "01948b20-0000-7000-8000-000000000031",
        "issue_identifier": "YANG-31",
        "issue_status": "done",
        "issue_status_category": "done"
      }
    ]
  },
  "linked_issues": [
    {
      "id": "01948b20-0000-7000-8000-000000000031",
      "identifier": "YANG-31",
      "title": "基于 PCB 缺陷数据集 v2 训练 YOLOv8s 检测模型",
      "status": "done",
      "status_category": "done",
      "status_name": "已完成",
      "status_color": "#3b82f6",
      "assignee_type": "agent",
      "assignee_id": "01948b00-0000-7000-8000-000000000099",
      "assignee_name": "模型训练智能体",
      "parent_issue_id": "01948b20-0000-7000-8000-000000000020",
      "parent_identifier": "YANG-20",
      "stage": 2,
      "relation_role": "input",
      "sources": ["training_job", "asset_location"],
      "output_assets": [
        {
          "asset_id": "01948b30-0000-7000-8000-000000000001",
          "version_id": "01948b30-0000-7000-8000-000000000002",
          "asset_name": "PCB 缺陷检测 YOLOv8s",
          "version_label": "v1",
          "kind": "model"
        }
      ],
      "updated_at": "2026-12-24T05:25:00Z"
    }
  ],
  "activities": [
    {
      "id": "training_job:01948b25-0000-7000-8000-000000000001",
      "kind": "training",
      "status": "succeeded",
      "title": "YOLO 检测训练 (yolov8s · 100 epochs)",
      "summary": "mAP@50 0.942 · 已发布模型 v1",
      "issue_id": "01948b20-0000-7000-8000-000000000031",
      "issue_identifier": "YANG-31",
      "version_id": "01948b10-0000-7000-8000-000000000002",
      "actor_type": "agent",
      "actor_name": "模型训练智能体",
      "occurred_at": "2026-12-24T05:18:00Z",
      "metadata": {
        "job_id": "01948b25-0000-7000-8000-000000000001",
        "output_asset_id": "01948b30-0000-7000-8000-000000000001",
        "output_version_id": "01948b30-0000-7000-8000-000000000002"
      }
    }
  ],
  "latest_evaluation": null,
  "evaluations": []
}
```

---

### 3.3 `GET /api/issues/{id}/assets`【提议新增端点，D5】

- **路由位置**：挂载于 `server/cmd/server/router.go:2213` 现有 `r.Route("/api/issues/{id}", ...)` 路由组内（自动经过 `RequireWorkspaceMember` + `TaskPolicyGuard`）。
- **身份与跨工作区防越权**：
  - 入口必须调用既有 `h.loadIssueForUser(w, r, chi.URLParam(r, "id"))`（见 `server/internal/handler/handler.go:1071`），同时支持 UUID 与人类可读工单号（如 `YANG-31`），并在内部强制校验 `issue.WorkspaceID == ctxWorkspaceID`；
  - 所有子表查询严格带 `WHERE workspace_id = issue.WorkspaceID`，回查 `asset` 与 `asset_version` 时同样带 `workspace_id = issue.WorkspaceID`，绝不发生跨工作区越权读取；
  - 对 `strict_allowlist` 任务令牌：`TaskPolicyGuard` 默认 fail-closed，除非后续显式加入 `issueScopedPlatformTools` 派生白名单，否则不会扩大智能体权限。
- **输入资产（`inputs`）vs 产出资产（`outputs`）精确判定矩阵**（逐表对照真实表结构与源码）：

| 数据源表 | 查询过滤条件（均带 `workspace_id`） | 归入 `inputs`（输入资产） | 归入 `outputs`（产出资产） |
| --- | --- | --- | --- |
| `asset_location` | `kind = 'issue' AND reference_id = issue.ID` | 默认归入 `inputs`（`asset_id`, `version_id`）；协作工单发起写入（`input:<template>`）及数据处理输入回写（`input:data_processing`）均归此处 | 仅当 `description` 带有受控前缀 `output:`（如后端自动回写 `output:training`、`output:annotation`、`output:data_processing`、`output:import`）时归入 `outputs` |
| `asset_import_proposal` | `issue_id = issue.ID` | 预留兼容分支：若 `target_asset_id IS NOT NULL` 且 `status = 'confirmed'` 则记录为参考输入（注：当前 `server/internal/handler/asset_zip_import.go:634-677` 的 `ConfirmAssetImportProposal` 恒通过 `Register` 新建资产，尚未消费 `target_asset_id`） | `result_asset_id IS NOT NULL AND result_version_id IS NOT NULL`（已确认导入产出） |
| `annotation_task` | `issue_id = issue.ID`（迁移 `693`） | `asset_id` + `version_id`（待标注源数据集版本） | `output_version_id IS NOT NULL`（以 `asset_id` + `output_version_id` 归入产出） |
| `dataset_processing_job` | `issue_id = issue.ID`（迁移 `695`） | 按 `job_type` 解析输入资产：<br>- `merge`：`source_refs.sources[].{asset_id, version_id}`<br>- `augment` / `clean`：`source_refs.{asset_id, version_id}`<br>- `model_preannotate`：按 **`params.{model_asset_id, model_version_id}` → `report.selected_model.candidate.{asset_id, version_id}`**（对应 `server/pkg/dataprocess/model_selector.go:23-27, 56-57` 的 `EvaluatedModelMatch.Candidate` 结构）→ **`preview_summary.{model_asset_id, model_version_id}`** 顺序分级回退提取预标注模型（确保默认 `selection_mode="best_matching"` 自动选模完整覆盖），并结合 `target_annotation_task_id` 对应任务源数据集版本 | `result_asset_id IS NOT NULL AND result_version_id IS NOT NULL`（`status = 'succeeded'`） |
| `training_job` | `issue_id = issue.ID`（迁移 `704`） | `dataset_asset_id` + `dataset_version_id`；以及（若非空）`base_model_asset_id` + `base_model_version_id` | `output_asset_id IS NOT NULL AND output_version_id IS NOT NULL`（`status = 'succeeded'`） |

- **去重与版本聚合规则**：同一方向（`inputs` 或 `outputs`）内按 `(asset_id, version_id)` 去重，合并 `sources[]`（如 `["asset_location", "training_job"]`）；批量查询 `asset` 与 `asset_version` 获取名称、类型、版本标签、三套治理态与归档标记（如资产已被删或归档则保留标记而非 500 报错）。
- **响应 JSON 契约示例**：

```json
{
  "issue_id": "01948b20-0000-7000-8000-000000000031",
  "issue_identifier": "YANG-31",
  "inputs": [
    {
      "asset_id": "01948b10-0000-7000-8000-000000000001",
      "version_id": "01948b10-0000-7000-8000-000000000002",
      "asset_name": "PCB 表面缺陷标注数据集",
      "version_label": "v2",
      "kind": "dataset",
      "publication_status": "published",
      "verification_status": "verified",
      "review_status": "approved",
      "archived_at": null,
      "sources": ["asset_location", "training_job"]
    }
  ],
  "outputs": [
    {
      "asset_id": "01948b30-0000-7000-8000-000000000001",
      "version_id": "01948b30-0000-7000-8000-000000000002",
      "asset_name": "PCB 缺陷检测 YOLOv8s",
      "version_label": "v1",
      "kind": "model",
      "publication_status": "published",
      "verification_status": "verified",
      "review_status": "pending",
      "archived_at": null,
      "sources": ["training_job"]
    }
  ]
}
```

---

### 3.4 从资产一键创建协作工单的原子性方案【方案对比与定案】

#### 方案对比

| 维度 | 方案 A（推荐定案）：新增 `POST /api/workspaces/{id}/assets/{assetId}/collaboration-issues` | 方案 B：扩展通用 `POST /api/issues` 增加 `asset_bindings` |
| --- | --- | --- |
| **权限与 `TaskPolicyGuard` 隔离** | 挂载在 `/api/workspaces/{id}/assets/{assetId}/...` 并强制 `assetAccess(..., write=true)` + `handler.RequireHumanActor`，天然拒绝 `mat_` 任务令牌与 `agent` 角色，绝不扩大智能体跨工单创建权限 | `POST /api/issues` 面向频道、快捷创建、多客户端共用，若开放 `asset_bindings` 需在通用路径额外加资产权限、归档态与策略守卫分支，耦合重 |
| **事务原子性与唤醒时机** | 在 `IssueService.Create` 内部扩展受控内部参数 `AssetBindings`，在同一 `tx` 内原子写入 `issue` + `asset_location(kind='issue')` + `asset_audit`，提交后再触发 `maybeEnqueueOnAssign` | 同需扩展 `IssueService.Create`，但客户端需自行拼装资产与项目校验 |
| **领域语义清晰度** | 显式校验资产未归档、版本归属当前工作区、自动继承资产 `project_id`（未指定时）、写入结构化资产上下文摘要，前端调用简洁 | 通用创建 DTO 膨胀，增加无关客户端维护负担 |

**结论**：采用 **方案 A**（专用入口 `POST /api/workspaces/{id}/assets/{assetId}/collaboration-issues`），底层**零重复造轮子**，直接调用 `h.IssueService.Create(...)` 复用全部工单创建校验、编号生成、自定义状态锁、父工单与 `stage` 屏障触发、WebSocket 广播与 `issue_trigger` 智能体唤醒链。

#### 原子性执行流（严格保序与防死锁）
1. **HTTP 边界校验**：
   - `h.assetAccess(w, r, true, false)` + `handler.RequireHumanActor`：校验工作区成员身份，拒绝 `task_token` / 机器凭据 / `agent` 角色（403）；同时 `policy.go:616` 将 `"collaboration-issues"` 列入 `assets` 永久禁止段；
   - 预读取目标 `asset`（快速拒绝不存在或已归档的 404/409）及 `version_id`（为空时解析最新 `asset_version`；最终权威校验下沉至事务行锁内执行，彻底消除 TOCTOU 竞态）；
   - 校验 `status`：先经 `resolveIssueStatusKey` 校验状态存在且未归档，**并显式拦截终态**（要求对应 `issue_status.category NOT IN ('done', 'closed')`，否则返回 `400 Bad Request`，防止创建时直接落入终态异常触发 `child_done`）；同步校验 `priority`、`stage`（`nil` 或 `>= 1`）、`assignee_type`/`assignee_id`（经 `validateAssigneePair` 复用私有智能体权限门控）、`parent_issue_id`（同工作区存在性）；
   - `project_id` 为空且资产有 `project_id` 且无父工单时，自动继承资产的 `project_id`（若指定了 `parent_issue_id`，则沿用 `IssueService.Create` 既有继承父工单 `project_id` 规则）。
2. **单一 PostgreSQL 事务（`IssueService.Create` 内 `tx`，严格遵守全局锁序 `workspace -> asset`）**：
   - 锁校验自定义状态（再次校验非 `done`/`closed` 终态）/ 父工单 / 项目 / 属性；
   - `AllocateIssueNumber`（**持有 `workspace` 行锁**）；
   - **严格在 `AllocateIssueNumber` 之后**执行 `q.LockAsset(ctx, workspace_id, asset_id)`，在持有统一锁序 `workspace -> asset` 下复核 `asset.ArchivedAt == nil`（若并发已归档返回 `409 Conflict`）并校验 `version_id` 归属 `(workspace_id, asset_id)`——该锁序与 `AssetService.SaveVersion` / `AssetService.Archive`（`server/internal/service/asset.go:474-483, 549-560` 的 `LockWorkspaceForChatSessionCreate -> LockAsset`）完全一致，**彻底杜绝 TOCTOU 与 AB-BA 死锁**；
   - `CreateIssue`（写入 `parent_issue_id`、`stage`，数据库触发器 `issue_child_event_insert` 自动写入 `issue_child_event(kind='attached')`）；
   - 调用专用 sqlc 语句 **`InsertAssetIssueLocation`**（不复用默认写 `'unknown'` 的旧 `CreateAssetLocation`）幂等写入 `asset_location`：`kind='issue'`、`reference_id=issue.ID`、`asset_id=asset.ID`、`version_id=version.ID`、显式写入 **`availability='available'`**、`description='input:' + flow_template`，并带 `ON CONFLICT (workspace_id, asset_id, version_id, reference_id, description) WHERE kind = 'issue' AND reference_id IS NOT NULL AND (description LIKE 'input:%' OR description LIKE 'output:%') DO NOTHING`（命中 3.5.2 节唯一部分索引 `uidx_asset_location_issue_binding`）；
   - 写入 `asset_audit`（`action='collaboration_issue_created'`）并 `TouchAsset`；
   - `tx.Commit(ctx)`。
3. **提交后副作用（严禁移入事务内，且绝不绕过既有守卫）**：
   - `IssueService.Create` 原生广播 `issue:created`；
   - `IssueService.Create` 原生调用 `s.maybeEnqueueOnAssign(...)`（遵循 `WillEnqueueRun`：`todo` 唤醒就绪智能体/小队，`backlog` 停放不唤醒；M1 同步让 `enqueueSquadLeaderTask` 返回实际创建的领队任务 `pgtype.UUID`，使 `enqueued_task_id` 在单智能体与小队唤醒时均返回真实任务 ID；当 `status=backlog`、分配给人类成员、未指派、或智能体/小队未就绪/未命中触发规则时，响应字段 `enqueued_task_id` 明确返回 `null`，前端绝不以 `enqueued_task_id === null` 判定创建失败，仅作为“已入队执行”辅助徽标）；
   - 若唤醒的智能体受 `strict_allowlist` 约束，其运行任务快照照常由 `TaskPolicyGuard` 锁定在当前工单的 4 个工单工具（`issue_get_current` / `issue_list_comments` / `issue_post_comment` / `issue_update_status`）+ 该智能体自身获批的共享 MCP 工具，零越权；
   - Handler 额外广播 `asset:changed`（载荷携带 `asset_id`、`version_id`、`issue_id`），驱动 `/assets` 列表、`/assets/[id]` 与 `/issues/[id]` 关联资产卡实时刷新。

#### 服务端托管 `asset_location(kind='issue')` 与草稿编辑 / 新建版本生命周期隔离（防数据丢失与 400 阻塞）

源码核查确认现有草稿编辑与新建版本链路存在 4 处直接冲突（`server/internal/service/asset.go:217, 350-367, 513`、`server/pkg/db/queries/asset.sql:63-64`、`server/internal/handler/issue.go:4464`、`packages/views/assets/asset-form.tsx:21-26`）：`DeleteAssetDraftLocations` 会无条件清空全部 `asset_location`、`AssetFormDialog` 在编辑草稿与新建版本时会原样回传 `detail.locations`、超过 20 条会触发 `len(v.Locations) > 20` 报 400、历史工单硬删除后悬空 `reference_id` 会触发 `ValidateAssetLocationReference` 永久阻塞编辑与建版。为此，M1 与 M2 强制落盘统一的 **服务端托管工单绑定隔离规范**：

1. **前后端统一判定谓词**：
   - 服务端托管工单绑定定义为：`kind == "issue" && (strings.HasPrefix(description, "input:") || strings.HasPrefix(description, "output:"))`（后端封装为 `service.IsManagedIssueLocation(kind, description)`，前端 `packages/core/assets/` 封装为 `isManagedIssueLocation(loc)`）；
   - 用户手动声明的来源位置（`external`、`preannotation`、`project_resource` 以及非 `input:`/`output:` 前缀的手动 `issue` 声明）继续归属用户表单管理。
2. **`DeleteAssetDraftLocations` 精确过滤（M1）**：
   - 修改 `server/pkg/db/queries/asset.sql:63-64` 为：
     `DELETE FROM asset_location WHERE workspace_id = $1 AND asset_id = $2 AND version_id = $3 AND NOT (kind = 'issue' AND (description LIKE 'input:%' OR description LIKE 'output:%'));`
   - 确保草稿 `SaveVersion` 永不删除服务端已写入的协作工单/作业绑定行。
3. **`SaveVersion` 写入隔离与配额豁免（M1）**：
   - `normalizeAssetVersion` 在校验前先剥离客户端提交的匹配 `IsManagedIssueLocation` 的条目（既阻止客户端伪造/重复注入，也确保即便旧版客户端回传了 `detail.locations` 中的系统绑定也不会报错）；
   - `len(v.Locations) > 20` 条数上限与 `writeChildren` 中的 `ValidateAssetLocationReference` **仅约束过滤后的用户手动声明位置**；服务端托管绑定既不计入 20 条用户上限，也不因历史工单硬删除而阻塞草稿编辑或新建版本。
4. **`AssetFormDialog` 前端剥离（M2）**：
   - 修改 `packages/views/assets/asset-form.tsx:21-26` 的 `initialVersion`，对 `detail.locations` 执行 `.filter(l => !isManagedIssueLocation(l))`，确保编辑草稿与 `newVersion=true` 新建版本均不把旧版本的服务端托管工单绑定拷贝到新版本，彻底消除跨版本污染与悬空引用 400。

#### 请求与响应 JSON 契约示例

请求 `POST /api/workspaces/{id}/assets/{assetId}/collaboration-issues`：

```json
{
  "version_id": "01948b10-0000-7000-8000-000000000002",
  "flow_template": "train",
  "title": "基于 PCB 表面缺陷标注数据集 (v2) 执行 GPU 模型训练",
  "description": "使用 yolov8s 训练 100 epochs，目标 mAP@50 >= 0.92，导出 best.onnx。",
  "status": "todo",
  "priority": "medium",
  "assignee_type": "agent",
  "assignee_id": "01948b00-0000-7000-8000-000000000099",
  "parent_issue_id": "01948b20-0000-7000-8000-000000000020",
  "stage": 2,
  "label_ids": [],
  "allow_duplicate": false
}
```

响应 `201 Created`（`enqueued_task_id` 契约为 `string | null`：单智能体或小队领队成功入队时返回任务 UUID，`backlog`/人工成员/未就绪时返回 `null`）：

```json
{
  "issue": {
    "id": "01948b20-0000-7000-8000-000000000041",
    "identifier": "YANG-41",
    "title": "基于 PCB 表面缺陷标注数据集 (v2) 执行 GPU 模型训练",
    "status": "todo",
    "status_category": "unstarted",
    "priority": "medium",
    "assignee_type": "agent",
    "assignee_id": "01948b00-0000-7000-8000-000000000099",
    "parent_issue_id": "01948b20-0000-7000-8000-000000000020",
    "stage": 2,
    "created_at": "2026-12-24T06:00:00Z",
    "updated_at": "2026-12-24T06:00:00Z"
  },
  "location": {
    "id": "01948b20-0000-7000-8000-000000000042",
    "kind": "issue",
    "reference_id": "01948b20-0000-7000-8000-000000000041",
    "asset_id": "01948b10-0000-7000-8000-000000000001",
    "version_id": "01948b10-0000-7000-8000-000000000002",
    "availability": "available",
    "description": "input:train"
  },
  "enqueued_task_id": "01948b20-0000-7000-8000-000000000043"
}
```

> **M1 同步补齐的输入/产出幂等回写（统一使用 `InsertAssetIssueLocation`）**：
> 1. **产出侧回写**：在 `training_artifact_publish.go`、`data_processing.go`、`annotation.go`、`asset_zip_import.go`（`ConfirmAssetImportProposal`）的发布/确认事务中，当 `issue_id` 非空时调用 `InsertAssetIssueLocation` 幂等写入 `asset_location(kind='issue', reference_id=issue_id, availability='available', description='output:<kind>')`，同时在发出的 `EventAssetChanged` 载荷中补带可选 `issue_id`；
> 2. **数据处理输入侧回写**：在人类 REST 与 MCP 提案共用的辅助函数 `createDataJobRecord`（`server/internal/handler/data_processing.go:222`，同时覆盖 `CreateDataProcessingJob` 与 `HarnessDataProcessing` 两类入口）中，当 `issue_id` 非空时，对解析出的输入源数据集（`merge` 的 `sources[]`、`augment`/`clean` 的 `source_refs`）及 `model_preannotate` 的目标模型（优先 `params`，自动选模取 `preview_summary`）调用 `InsertAssetIssueLocation` 幂等写入 `asset_location(kind='issue', reference_id=issue_id, availability='available', description='input:data_processing')`，补齐源数据集/预标注模型详情页 `/workflow` 的输入侧作业覆盖。

---

### 3.5 数据库迁移与索引硬核查（截至当前最新迁移 `729`）

#### 3.5.1 现有索引逐表核查清单（来源：`server/migrations/605..729`）

| 目标表 | 当前已存在索引（迁移号 + 真实索引名 + 索引列与谓词） | 覆盖结论与缺口分析 |
| --- | --- | --- |
| **`asset_location`** | - `613` `asset_location_id_unique (id)`<br>- `614` `asset_location_parent (workspace_id, version_id, id)` | **存在 3 处缺口**：<br>1. 列表批量查某批 `asset_id` 关联的工单缺少 `(workspace_id, asset_id, ...)` 前导索引；<br>2. 工单详情反查 `GET /api/issues/{id}/assets` 与 `?issue_id=` 筛选缺少 `(workspace_id, reference_id, ...)` 索引；<br>3. 缺少服务端托管工单绑定的并发唯一部分索引，重试回写无法实现 `ON CONFLICT DO NOTHING` 幂等。 |
| **`asset_relation`** | - `615` `asset_relation_id_unique (id)`<br>- `616` `asset_relation_parent (workspace_id, asset_id, version_id)` | **存在 2 处缺口**：<br>1. 表结构（迁移 `605`）无 `source_asset_id` 列，上游递归第 2 跳起仅知 `version_id` 不知 `asset_id`，无法命中 `asset_relation_parent`，缺 `(workspace_id, version_id, source_version_id)`；<br>2. 下游查询（`source_version_id -> version_id`）无索引，缺 `(workspace_id, source_version_id, version_id)`。 |
| **`asset_evaluation`** | - `644` `idx_evaluation_id (id)`<br>- `645` `idx_evaluation_run (workspace_id, training_run_id)` | **存在 1 处缺口**：模型详情按 `(workspace_id, model_version_id, created_at DESC, id DESC)` 拉取最新与历史评估记录无索引。注：当前表**尚无 `issue_id` 列**，Phase 2 引入评估智能体时再另行迁移添加。 |
| **`asset_import_proposal`** | - `665` `asset_import_proposal_id_idx (id)`<br>- `666` `asset_import_proposal_ws_idx (workspace_id, status, created_at DESC)` | **存在 2 处缺口**：按 `issue_id` 查工单产出、按 `result_asset_id` 查资产导入记录均无索引。注：`target_asset_id` 当前未被 `ConfirmAssetImportProposal` 消费，列表聚合暂不查询该列，不建冗余索引。 |
| **`annotation_task`** | - `669` `annotation_task_id_idx (id)`<br>- `670` `annotation_task_ws_status_idx (workspace_id, status, updated_at DESC)`<br>- `671` `annotation_task_assignee_idx (workspace_id, annotator_id, status)`<br>- `672` `annotation_task_reviewer_idx (workspace_id, reviewer_id, status)`<br>- `673` `annotation_task_op_idx (workspace_id, create_operation_id) WHERE create_operation_id IS NOT NULL`<br>- **`694` `idx_annotation_task_issue_id (workspace_id, issue_id, updated_at DESC) WHERE issue_id IS NOT NULL`** | `issue_id` 路径**已由迁移 `694` 完整覆盖，严禁重复建索引**。<br>**存在 1 处缺口**：按 `(workspace_id, asset_id, updated_at DESC)` 查某资产的标注任务历史无索引。 |
| **`dataset_processing_job`** | - `696` `idx_dataset_processing_job_ws_created (workspace_id, created_at DESC, id DESC)`<br>- `697` `idx_dataset_processing_job_chat_issue (workspace_id, chat_session_id, issue_id, status)`<br>- `698` `idx_dataset_processing_job_status_queue (status, created_at ASC) WHERE status IN ('queued','running')`<br>- `699` `uidx_dataset_processing_job_operation (workspace_id, operation_id) WHERE ...` | **注意**：迁移 `697` 的第二前导列为 `chat_session_id`，无法高效服务仅按 `(workspace_id, issue_id)` 的工单查询。<br>**存在 3 处缺口**：按 `issue_id`、按 `result_asset_id`、按 `target_asset_id` 均缺部分索引。 |
| **`training_job`** | - `705` `training_job_id_idx (id)`<br>- `706` `training_job_operation_idx`<br>- `707` `training_job_queue_idx`<br>- `708` `training_job_worker_lease_idx`<br>- `709` `training_job_project_status_idx (workspace_id, project_id, status)`<br>- `714` `training_job_workspace_created_idx (workspace_id, created_at DESC, id DESC)`<br>- `727` `training_job_execution_token_due_idx` | **存在 4 处缺口**：按 `issue_id`、按 `dataset_asset_id`、按 `base_model_asset_id`（微调基础模型关联）、按 `output_asset_id` 均缺索引。 |

#### 3.5.2 提议新增迁移清单（编号 `730`–`745`，共 16 个并发索引，零改表、零外键）

严格遵守 `AGENTS.md` 数据库与迁移规则：
- 不添加任何外键（Foreign Key）、不添加级联删除/更新；
- 每个 `CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT EXISTS` 独占 **1 个独立单语句迁移文件**（对应 `down.sql` 为单语句 `DROP INDEX CONCURRENTLY IF EXISTS`）；
- 全部 **16 个**版本必须逐一登记到 `server/cmd/migrate/main.go` 的 `concurrentIndexCleanups` 映射表（以支持失败中断后自动清理 `INVALID` 索引重试），且**严禁**登记到 `concurrentDownIndexCleanups`（因为 `down.sql` 执行的是 `DROP` 而非重建索引，详见 `server/cmd/migrate/migrate_mul5999_index_retry_test.go` 与 `training_migrations_test.go` 校验规则）。

| 迁移编号 | 迁移文件名（`.up.sql` / `.down.sql`） | 索引名（登记至 `concurrentIndexCleanups`） | 目标表与完整索引定义 | 服务查询路径 |
| --- | --- | --- | --- | --- |
| **730** | `730_asset_location_issue_asset_idx` | `idx_asset_location_issue_asset` | `ON asset_location (workspace_id, asset_id, created_at DESC) WHERE kind = 'issue' AND reference_id IS NOT NULL` | `/assets` 列表批量查 `linked_issue_summary`、`/assets/{id}/workflow` |
| **731** | `731_asset_location_issue_ref_idx` | `idx_asset_location_issue_ref` | `ON asset_location (workspace_id, reference_id, asset_id) WHERE kind = 'issue' AND reference_id IS NOT NULL` | `GET /api/issues/{id}/assets`、`?issue_id=` 筛选 |
| **732** | `732_asset_location_issue_binding_uidx` | `uidx_asset_location_issue_binding`（`UNIQUE`） | `ON asset_location (workspace_id, asset_id, version_id, reference_id, description) WHERE kind = 'issue' AND reference_id IS NOT NULL AND (description LIKE 'input:%' OR description LIKE 'output:%')` | `InsertAssetIssueLocation` 幂等 `ON CONFLICT DO NOTHING` 防重（谓词收窄至服务端托管前缀，零风险保护存量/手动空说明 `kind='issue'` 行） |
| **733** | `733_asset_relation_version_source_idx` | `idx_asset_relation_version_source` | `ON asset_relation (workspace_id, version_id, source_version_id)` | 双向血缘图上游递归每一跳 Index-Only Scan（弥补 `asset_relation` 无 `source_asset_id`） |
| **734** | `734_asset_relation_source_version_idx` | `idx_asset_relation_source_version` | `ON asset_relation (workspace_id, source_version_id, version_id)` | 双向血缘图下游遍历（`source_version_id -> version_id`） |
| **735** | `735_asset_evaluation_model_version_idx` | `idx_asset_evaluation_model_version` | `ON asset_evaluation (workspace_id, model_version_id, created_at DESC, id DESC)` | 模型详情核心评估指标卡与评估历史 |
| **736** | `736_asset_import_proposal_issue_idx` | `idx_asset_import_proposal_issue` | `ON asset_import_proposal (workspace_id, issue_id, updated_at DESC) WHERE issue_id IS NOT NULL` | `GET /api/issues/{id}/assets` 查导入产出 |
| **737** | `737_asset_import_proposal_result_asset_idx` | `idx_asset_import_proposal_result_asset` | `ON asset_import_proposal (workspace_id, result_asset_id, updated_at DESC) WHERE result_asset_id IS NOT NULL` | `/assets` 列表与 `/workflow` 查导入来源工单 |
| **738** | `738_annotation_task_asset_idx` | `idx_annotation_task_asset` | `ON annotation_task (workspace_id, asset_id, updated_at DESC)` | `/assets` 列表与 `/workflow` 查标注任务关联工单（`issue_id` 复用迁移 `694`） |
| **739** | `739_dataset_processing_job_issue_idx` | `idx_dataset_processing_job_issue` | `ON dataset_processing_job (workspace_id, issue_id, updated_at DESC) WHERE issue_id IS NOT NULL` | `GET /api/issues/{id}/assets`（弥补 `697` 前导列为 `chat_session_id` 的盲区） |
| **740** | `740_dataset_processing_job_result_asset_idx` | `idx_dataset_processing_job_result_asset` | `ON dataset_processing_job (workspace_id, result_asset_id, updated_at DESC) WHERE result_asset_id IS NOT NULL` | `/assets` 列表与 `/workflow` 查数据处理产出工单 |
| **741** | `741_dataset_processing_job_target_asset_idx` | `idx_dataset_processing_job_target_asset` | `ON dataset_processing_job (workspace_id, target_asset_id, updated_at DESC) WHERE target_asset_id IS NOT NULL` | `/assets` 列表与 `/workflow` 查向已有资产写入的数据处理作业 |
| **742** | `742_training_job_issue_idx` | `idx_training_job_issue` | `ON training_job (workspace_id, issue_id, updated_at DESC) WHERE issue_id IS NOT NULL` | `GET /api/issues/{id}/assets` 查训练输入与产出模型 |
| **743** | `743_training_job_dataset_asset_idx` | `idx_training_job_dataset_asset` | `ON training_job (workspace_id, dataset_asset_id, created_at DESC)` | 数据集列表与 `/workflow` 查下游训练工单 |
| **744** | `744_training_job_base_model_asset_idx` | `idx_training_job_base_model_asset` | `ON training_job (workspace_id, base_model_asset_id, created_at DESC) WHERE base_model_asset_id IS NOT NULL` | 模型列表与 `/workflow` 查以此模型作为微调底座的训练工单 |
| **745** | `745_training_job_output_asset_idx` | `idx_training_job_output_asset` | `ON training_job (workspace_id, output_asset_id, created_at DESC) WHERE output_asset_id IS NOT NULL` | 模型列表与 `/workflow` 查上游训练来源工单 |

---

## 4. 前端类型、Zod Schema、实时同步与 5 语言国际化

### 4.1 Zod Schema 与 API 兼容性（`packages/core/api/`）

严格遵守 `AGENTS.md` API 兼容规范：已安装的 Desktop 客户端可能与新版后端通信，**所有 UI 消费的 JSON 必须经过 Zod Schema + `parseWithFallback`（`packages/core/api/schema.ts`），严禁 `as T` 强转**。

- **`packages/core/api/asset-schemas.ts` 与 `packages/core/api/training-schemas.ts` 扩展清单**：
  1. 新增 `LinkedIssueRefSchema`（`id`、`identifier`、`title`、`status`、`status_category` 兜底 `.catch("unstarted")`、`status_name` 默认 `""`、`status_color` 默认 `""`、`assignee_type` 可空、`assignee_id` 可空、`assignee_name` 默认 `""`、`parent_issue_id` 可空、`parent_identifier` 默认 `""`、`stage` 可空正整数、`relation_role` 未知值 `.catch("reference")`、`updated_at`）；
  2. 新增 `LinkedIssueSummarySchema`（`total_linked_issues` 默认 `0`、`active_issue_count` 默认 `0`、`primary_issue` 默认 `null`）；
  3. 扩展 `AssetRecordSchema`：保留 `asset` 与 `version` 原字段不变，新增 `linked_issue_summary: LinkedIssueSummarySchema.optional()` 并 `.transform(...)` 规范化为 `linkedIssueSummary`（旧后端缺省时安全落为 `{ totalLinkedIssues: 0, activeIssueCount: 0, primaryIssue: null }`）；
  4. 新增 `AssetWorkflowSchema`（对应 `GET /api/workspaces/{id}/assets/{assetId}/workflow`，含 `LineageNodeSchema`、`LineageEdgeSchema`、`WorkflowActivityItemSchema`、`AssetEvaluationSummarySchema`，包含 `latest_evaluation`（默认 `null`）与 `evaluations`（最多 10 条评估摘要数组，默认 `[]`），所有枚举字段均使用 `.catch("unknown")` 兼容 Phase 2 未来扩展类型）；
  5. 新增 `IssueLinkedAssetsSchema`（对应 `GET /api/issues/{id}/assets`，`inputs` / `outputs` 默认 `[]`）与 `CollaborationIssueCreateResponseSchema`（`enqueued_task_id` 定义为 `z.string().nullable().catch(null)`）；
  6. 扩展 `packages/core/api/training-schemas.ts` 的 `TrainingJobUpdatedSchema`：追加可选字段 `issue_id: text.optional()` 与 `status_changed: z.boolean().optional()`，供冷缓存实时联动消费；
  7. 在 `packages/core/api/assets.test.ts` 与训练 Schema 测试中为所有新增与扩展 Schema 补齐畸形响应、缺省字段与未知枚举回退单测。
- **Core 客户端参数映射、托管位置工具与 Query Keys 规划（`packages/core/api/client.ts`、`packages/core/assets/`、`packages/core/issues/queries.ts`）**：
  - `packages/core/assets/types.ts`：
    - 扩展 `AssetFilters` 增加 5 个可选字段：`issueId?`、`issueStatus?`、`issueStatusCategory?`、`assigneeId?`、`hasLinkedIssue?`（`"true" | "false"`）；
    - 更新 `assetQueryParams(filters, cursor, limit)` 的 camelCase → snake_case 映射表，补齐 `issueId -> issue_id`、`issueStatus -> issue_status`、`issueStatusCategory -> issue_status_category`、`assigneeId -> assignee_id`、`hasLinkedIssue -> has_linked_issue`，避免透传 camelCase 触发 `server/internal/handler/asset.go:100` 严格白名单 400；
    - 导出纯函数 `isManagedIssueLocation(loc)`（判定 `loc.kind === "issue" && (loc.description.startsWith("input:") || loc.description.startsWith("output:"))`），供 `AssetFormDialog`（`packages/views/assets/asset-form.tsx:21-26`）在编辑草稿与 `newVersion=true` 初始化时剥离服务端托管绑定。
  - `packages/core/api/client.ts`：扩展 `listAssets(wsId, filters, cursor, limit?)` 接收并向 `assetQueryParams` 透传可选 `limit` 参数（清单视图默认 `20`，流转视图传 `60`）；新增 `getAssetWorkflow`、`createAssetCollaborationIssue`、`getIssueAssets` 客户端方法；
  - `packages/core/assets/queries.ts` & `packages/core/issues/queries.ts`：
    - 扩展 `assetKeys.list(wsId, filters, cursor, limit = 20)` 与 `assetListOptions(wsId, filters, cursor, limit = 20)` 支持 `limit` 透传；
    - 新增 `assetKeys.workflow(wsId, assetId, versionId = "")` → `["assets", wsId, "detail", assetId, versionId, "workflow"]`；
    - 新增 `issueKeys.assets(wsId, issueId)` → `["issues", wsId, "detail", issueId, "assets"]`；
    - 所有工作区级 Query Key 显式携带 `wsId`，遵守多工作区隔离约束。

### 4.2 WebSocket 实时同步与缓存联动矩阵

基于 `server/pkg/protocol/events.go` 与 `packages/core/realtime/use-realtime-sync.ts` 真实冒号事件名，建立以下精细化缓存联动（全部跨资源刷新统一使用 `refetchType: "active"` + 100ms–300ms 防抖，杜绝非活跃页面或流式日志引发的请求风暴）。

**关键架构改造点（针对现有 `use-realtime-sync.ts:176-227, 886-897, 1107-1193`）**：
1. **后端补齐事件载荷（M1）**：
   - `server/internal/service/training_service.go:222` 的 `EventTrainingJobUpdated` 载荷新增可选 `issue_id`（非空时携带）与 `status_changed`（仅在状态跃迁如 `proposed→queued→running→succeeded/failed/cancelled` 时为 `true`，纯进度/指标/日志上报为 `false`）；
   - `asset_workflow.go`、`asset_zip_import.go`、`annotation.go`、`server/internal/service/training_service.go:783`（训练模型发布）与 `server/internal/service/data_processing.go:281-290`（数据处理完成）在关联工单触发的 `EventAssetChanged` 载荷中补带可选 `issue_id`；
   - `server/internal/service/data_processing.go` 的 `EventDataJobUpdated` 确保携带 `issue_id` 与 `status`。
2. **前端将 `asset:changed` 与 `data_job:updated` 迁出 `refreshMap`（M3）**：
   - 现有 `refreshMap` 处理器签名为无参 `() => void`，无法读取事件 payload；M3 将 `asset:changed` 与 `data_job:updated` 从 `refreshMap` 移除，加入 `specificEvents`（防止双重失效），改为独立的 `ws.on("asset:changed", ...)` 与 `ws.on("data_job:updated", ...)` 监听，从而基于载荷精确执行 `issue_id` 定向失效与终态过滤；
3. **训练作业冷缓存状态判定（M3）**：
   - 现有 `onTrainingJobUpdated` 仅依赖 `trainingKeys` 缓存计算 `statusChanged`——用户未打开过 `/training` 时 `knownJobs` 为空导致 `statusChanged` 恒为 `false`。M3 改为优先消费服务端下发的 `payload.status_changed === true`，并维护模块级轻量 `Map<jobId, status>` 作为旧后端兼容兜底（首次未知状态或状态变化时记入并判定跃迁），确保用户仅停留在 `/assets` 或 `/issues/[id]` 时也能实时感知 `proposed→queued→running→succeeded` 全流程变更，同时对每秒指标/日志上报保持零资产刷新。

| 真实 WebSocket 事件名 | 后端触发源与载荷增强 | 现有前端处理（实测） | 本方案新增 / 增强联动行为 |
| --- | --- | --- | --- |
| `asset:changed` | 资产创建/发布/归档、导入确认、标注发布、训练产出、协作工单发起（M1 补可选 `issue_id`） | `refreshMap.asset` 无载荷失效 `assetKeys.all(wsId)` | **迁出 `refreshMap` 并入 `specificEvents`，改 `ws.on`**；防抖失效活跃 `assetKeys.all(wsId)`，若载荷带 `issue_id` 定向失效 `issueKeys.assets(wsId, issueId)`，否则仅失效当前挂载的活跃工单资产卡（`refetchType: "active"`） |
| `issue:created` | 新建工单、从资产发起协作工单 | `onIssueCreated(qc, wsId, issue)` | 防抖失效活跃中的 `assetKeys.all(wsId)`（仅 `refetchType: "active"`，仅当用户正停留在 `/assets` 或 `/assets/[id]` 时触发刷新） |
| `issue:updated` | 工单状态/负责人/标题/父子阶段变更 | `onIssueUpdated` + inbox 同步 | 当 `status_changed \|\| assignee_changed \|\| title/parent/stage` 变化时，防抖失效活跃中的 `assetKeys.all(wsId)`（确保 `/assets` 流转视图卡片自动跨列移动、`/assets/[id]` 脉络条与记录实时更新） |
| `issue:deleted` | 删除工单 | `onIssueDeleted` + inbox 同步 | 防抖失效活跃中的 `assetKeys.all(wsId)` |
| `issue_status:changed` | 管理员编辑/重排/归档自定义状态 | 失效 `issueStatusKeys.all(wsId)` 与表格分组 | 已自动重绘 `/assets` 流转视图自定义状态名称/颜色；若存在状态归档，按需刷新活跃资产列表 |
| `comment:created` | 智能体或人类在工单发评论 | 更新工单评论缓存 | 若当前打开 `/assets/[id]` 且该 `issue_id` 在已缓存 `linked_issues` 中，防抖刷新活跃 `workflow` 查询（非关联工单零触发） |
| `data_job:updated` | 数据处理与预标注作业进度/终态（携带 `issue_id`、`status`） | `refreshMap.data_job` 无载荷失效 | **迁出 `refreshMap` 并入 `specificEvents`，改 `ws.on`**；保留原三类刷新并改为 `refetchType: "active"`；当载荷 `status` 进入终态（`succeeded`/`failed`/`cancelled`）且含 `issue_id` 时，额外定向失效活跃 `issueKeys.assets(wsId, issueId)` |
| `training_job:updated` | GPU 训练作业进度/终态（M1 补可选 `issue_id` 与 `status_changed`） | `onTrainingJobUpdated` 依赖 `knownJobs` 缓存 | **严禁在每条指标/日志进度帧刷新资产**；优先消费 `payload.status_changed \|\| terminal`（配合模块级 `Map<jobId, status>` 冷缓存兜底），触发时防抖失效活跃 `assetKeys.all(wsId)`，若载荷含 `issue_id` 则定向失效活跃 `issueKeys.assets(wsId, issueId)` |
| `task:message` | 智能体对话流式输出 | 已隔离在 `specificEvents` 中不走通用刷新 | **保持隔离**，绝不触发任何资产或工单关联资产刷新 |

### 4.3 5 语言国际化与零品牌泄露规范

- **5 套语言包目录**（实测位于 `packages/views/locales/`）：
  - `en`、`zh-Hans`、`fr`、`ja`、`ko`（注意简体中文目录为 `zh-Hans`，并由 `packages/views/locales/parity.test.ts` 强制校验 5 语言键集合 100% 对等）。
- **Key 规划（落盘至 `assets.json` 与 `issues.json`，不新增无谓 namespace）**：
  - `assets.json` 新增分组键：
    - `views.{table,flow}`（清单视图 / 工单流转视图）
    - `flow_columns.{none,unstarted,in_progress,in_review,blocked,done,cancelled,empty}`
    - `readiness.{draft,published,approved_dataset,approved_model,verification_failed,review_rejected,archived}`
    - `collab_issue.{trigger,title,bind_asset,flow_goal,templates.{process,annotate,train,eval,convert,preannotate,custom},assignee,initial_status,status_todo_hint,status_backlog_hint,parent_toggle,parent_placeholder,stage_label,stage_hint,submit,created_toast,open_issue}`
    - `import_modal.{title,tabs.{dataset,model,video},auto_publish}`
    - `add_file_modal.{title,tabs.{upload,zip,attachment}}`
    - `detail_tabs.{files,workflow}`、`lineage.{title,current,planned,truncated_upstream,truncated_downstream,future_cta}`、`tech_drawer.{title,governance,receipt,versions,evaluation_context,locations_metadata}`、`more_menu.{manual_shortcuts,asset_management,manual_process,open_annotation,manual_train,manual_preannotate}`
  - `issues.json` 新增分组键：
    - `linked_assets.{title,inputs,outputs,empty,view_asset,sources.{asset_location,asset_import_proposal,annotation_task,dataset_processing_job,training_job,evaluation_job,conversion_job}}`
- **文案与品牌约束**：
  - 遵循 `AGENTS.md` UI Copy 原则：不复述标题与按钮含义，只在有非显而易见后果处（如 `todo` 立即唤醒 vs `backlog` 停放、`stage` 阶段屏障、管理员发布权限、审核未通过告警）写简短单句提示；
  - 5 语言文案与代码注释面向用户部分**零上游品牌禁用词**，每个里程碑合并前必须跑通 `bash scripts/check-brand-leak.sh`（0 泄露）与 `pnpm --filter ./packages/views test parity`。

---

## 5. Phase 2 扩展底座契约（模型评估智能体 & 模型转换智能体即插即用）

### 5.1 统一智能体能力配置与策略生效底座（无角色特例）

当前平台已经建立统一的智能体能力边界机制（`server/pkg/agentpolicy/`、`server/internal/middleware/task_policy_guard.go`）：
- **统一配置面**：管理员在工作区共享 MCP 库注册、发现并固定（pin）HTTP MCP 工具，智能体所有者在同一套可视化能力边界配置页勾选工具，后端统一由 `ComposeAgentPolicyYAML` 生成 Schema v2 `strict_allowlist` 策略版本并激活；
- **统一运行期守卫**：任务派发时冻结不可变策略快照，所有 `strict_allowlist` 智能体自动获得 3 个通用只读平台工具（`read_attachment`、`inspect_zip_attachment`、`list_workspace_members`）+ 4 个当前工单协作工具（`issue_get_current`、`issue_list_comments`、`issue_post_comment`、`issue_update_status`，仅允许流转至 `in_progress`/`blocked`/`in_review`，`done` 归人类/协调者所有），叠加各自获批的 MCP 工具与 `DeriveAllowedRoutes` 派生路由，由 `TaskPolicyGuard` 执行 fail-closed 拦截。

**Phase 2 强制遵守规则**：
- 未来接入 **模型评估智能体** 与 **模型转换智能体** 时，只需在 `mcp-tools` 新增对应的无状态领域套件（如 `/mcp/evaluation`、`/mcp/conversion`），按完全相同的「注册共享 MCP → 工具发现与固定 → 可视化勾选生成 Schema v2 策略版本 → 工单触发运行」流程生效；
- **严禁**为评估/转换角色在前端或后端编写独立配置页、角色特判分支、绕过人工确认门控的直写路径，或创建与 `/mcp/assets`、`/mcp/training` 重叠的别名 MCP 服务。

### 5.2 标准扩展契约：`WorkflowActivityItem` 与 `LineageNode`

为确保 Phase 2 新角色接入后 `/assets`、`/assets/[id]`、`/issues/[id]` **零页面重构自动融合**，M1 即锁定以下可扩展枚举与 JSON 结构（前端对未知枚举按中性标签安全降级渲染）：

```json
{
  "workflow_activity_kinds": [
    "import",
    "data_processing",
    "annotation",
    "training",
    "evaluation",
    "conversion",
    "audit",
    "unknown"
  ],
  "lineage_node_kinds": [
    "asset_version",
    "planned_asset",
    "unknown"
  ],
  "lineage_relation_kinds": [
    "derived_from",
    "fine_tuned_from",
    "converted_from",
    "evaluated_on",
    "unknown"
  ]
}
```

### 5.3 Phase 2 即插即用接入路径

| Phase 2 新能力 | 后端数据接入点 | 前端零大改自动生效效果 |
| --- | --- | --- |
| **模型评估智能体（`evaluation_job`）** | 1. 迁移新增 `evaluation_job` 表（含 `issue_id`、`model_asset_id`、`model_version_id`、`dataset_version_id`）并在 `asset_evaluation` 新增可空列 `issue_id` + 对应并发索引；<br>2. 在 `/assets/{id}/workflow` 与 `/issues/{id}/assets` 聚合器中注册 `evaluation` 分支（产出 `kind="evaluation"` 活动、边标签 `evaluated_on` 与最新评估指标卡）。 | - 模型详情 KPI 卡自动展示最新盲测集指标；<br>- 流转脉络条自动展示评估工单边；<br>- 流转记录 Tab 自动渲染评估记录；<br>- 发起协作工单「模型评估」模板自动匹配拥有评估 MCP 能力的智能体。 |
| **模型转换智能体（`conversion_job`）** | 1. 迁移新增 `conversion_job` 表（含 `issue_id`、`source_model_version_id`、`output_asset_id`、`output_version_id`、`target_format`）；<br>2. 转换成功后直接写入**表约束已原生支持的 `asset_relation(kind='converted_from')`**（迁移 `605` 已定义）与 `asset_location(kind='issue', description='output:conversion')`；<br>3. 在聚合器中注册 `conversion` 分支（`kind="conversion"`）。 | - 无需改动 `asset_relation` 约束；<br>- 源模型与边缘转换模型（ONNX / TensorRT / RKNN）自动在流转脉络条串接；<br>- 工单「关联资产卡」自动把源模型归入输入、边缘模型归入产出。 |

---

## 6. 兼容性矩阵与零破坏保障

| 既有能力 / 契约 | 真实代码锚点 | 本次改造影响 | 零破坏保障措施 |
| --- | --- | --- | --- |
| **`/mcp/assets`（4 工具）** | `server/pkg/mcptools/server.go` (`AssetTools`: `asset_search`, `asset_get`, `asset_list_versions`, `asset_get_lineage`) | 无破坏；仅 `GET /assets` 返回新增可选字段 `linked_issue_summary` | MCP 侧按既有字段解析完全兼容；`GET /assets` 未传新参数时默认 `publication=published` 行为不变；`GET /assets/{id}/lineage` 保持原样不改签 |
| **`/mcp/annotation`（9 工具）** | `server/pkg/mcptools/server.go` (`AnnotationTools`: `annotation_get_spec`, `annotation_list_tasks`, `annotation_get_task`, `annotation_read_image`, `annotation_propose_asset_import`, `annotation_propose_task`, `annotation_save_ai_draft`, `annotation_find_matching_models`, `annotation_propose_model_preannotate`) | 零改动 | 全套路由与提案确认流保持原样；工单发起后自动通过 `annotation_task.issue_id` 双向呈现 |
| **`/mcp/data-processing`（10 工具）** | `server/pkg/mcptools/data_processing.go` (`DataProcessingTools`: `data_list_local_entries`, `data_probe_video`, `data_analyze_dataset`, `data_preview_merge`, `data_propose_merge`, `data_propose_augment`, `data_propose_extract_frames`, `data_propose_clean`, `data_list_jobs`, `data_get_job`) | 零改动 | 全部 4 类数据处理工具 + 预标注提案流保持原样；UI「更多 → 人工数据处理」完整保留人工直通 |
| **`/mcp/training`（11 工具）** | `server/pkg/mcptools/training.go` (`TrainingTools`: `training_list_datasets`, `training_get_dataset`, `training_list_workers`, `training_get_capabilities`, `training_preview_recipe`, `training_list_jobs`, `training_get_job`, `training_get_logs`, `training_get_metrics`, `training_propose_job`, `training_propose_cancel`) | 零改动（以上 4 套合计 **34 个 MCP 工具**全部零破坏） | `training_job` 全套控制面与 Worker 协议零改动；新版 `DatasetTrainingDialog` 保留在详情「更多」菜单 |
| **内置 2D 标注工作台** | `server/internal/handler/annotation.go`、`packages/views/assets/asset-annotation.tsx` | 入口收敛至详情「更多 → 进入 2D 标注工作台」 | 所有标注任务创建、编辑、审核与版本发布 API 与工作台页面零破坏 |
| **数据处理 4 工具** | `server/internal/service/data_processing.go`、`packages/views/assets/data-processing-dialogs.tsx` | 视频抽帧入统一导入弹窗；增强/清洗/合并入详情「更多」与协作工单 | 后端 `/data-jobs/*` 路由、作业执行器与前端弹窗内部提交逻辑零破坏 |
| **GPU 训练中心** | `server/internal/handler/training.go`、`packages/views/training/`、`DatasetTrainingDialog` | 保持独立训练作业中心不变；详情页仅调整发起按钮归位至「更多」与协作工单 | 训练提案确认、Worker 拉取、指标日志与模型发布零破坏 |
| **`infer-runner` 自动选模与预标注** | `server/internal/handler/data_processing.go:775` (`ListMatchingModelsForAnnotationTask`)、`server/internal/inference/executor.go` | 零改动 | 不改变 `role='weights'` 文件规范、`manifest_digest` 与 `weights_object_key` 选模契约 |
| **旧版 `asset_training_run` / `asset_training_approval` API（D4）** | `server/cmd/server/router.go:1809-1813, 1856-1857`、`server/internal/handler/asset_training.go`、`packages/core/api/asset-training*` | **仅移除 `asset-detail.tsx` 对 `AssetTrainingPanel` 的渲染挂载** | 后端表、HTTP 路由、sqlc 查询、Go 测试与前端 core API/Schema 全部保留兼容不删除 |
| **既有 URL 书签与 Desktop 路由** | `apps/web/app/[workspaceSlug]/(dashboard)/assets/**`、`apps/desktop/src/renderer/src/routes.tsx`、`packages/core/paths/paths.ts` | 零新增路由；新增可选查询参数 | `/assets` 原 12 个参数、`/assets/{id}?version={versionId}` 与 Desktop Tab 导航完全向下兼容 |

---

## 7. 里程碑拆解与开发 / 审查 / 验收排期（M1 → M2 → M3）

整体拆分为 **3 个可独立合入、独立回滚、边界清晰的里程碑**，严格按照“先底座契约与性能索引 → 再资产双页重构 → 最后工单对称闭环与全链路实时/浏览器验收”的顺序推进。

### M1：后端双向聚合、原子发起协作工单、并发索引迁移与测试

- **交付范围**：
  1. 新增 **16 个**单语句并发索引迁移 `730`–`745`（`CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT EXISTS`，含 `uidx_asset_location_issue_binding` 幂等唯一键、`idx_asset_relation_version_source` 上游血缘索引、`dataset_processing_job.target_asset_id` 与 `training_job.base_model_asset_id` 索引），全部登记至 `server/cmd/migrate/main.go` 的 `concurrentIndexCleanups`（严禁登记至 `concurrentDownIndexCleanups`）；
  2. 新增 sqlc 查询（含专用 `InsertAssetIssueLocation` 显式写 `availability='available'` + `ON CONFLICT DO NOTHING`，以及修改 `DeleteAssetDraftLocations` 排除服务端托管 `kind='issue'` 行）并执行 `make sqlc` 重新生成代码；
  3. 落盘服务端托管 `asset_location` 生命周期隔离（`IsManagedIssueLocation`、`SaveVersion` 剥离客户端托管行且 `<= 20` 上限与引用校验仅针对用户手动位置）；
  4. 加固 Layer-4 路由隔离：在 `/api/workspaces/{id}/assets` 子路由挂载 `middleware.TaskPolicyGuard(queries)`，并在 `server/pkg/agentpolicy/policy.go:616` 将 `"workflow"` 与 `"collaboration-issues"` 加入 `assets` 永久禁止段；
  5. 扩展 `GET /api/workspaces/{id}/assets`（在 `AssetFilters` 结构体新增 5 个带 `omitempty` tag 的 `string` 筛选字段以保持 `AppliedFilters` 结构体零破坏并兼容旧 Desktop `z.record(z.string(), z.string())` + 三类精确 SQL 筛选含 `DISTINCT ON` `primary_issue` + 防 N+1 批量装配；对 `task_token`/机器/智能体调用拒绝工单筛选并返回 403 且省略 `linked_issue_summary`）；
  6. 新增 `GET /api/workspaces/{id}/assets/{assetId}/workflow`（强制 `RequireHumanActor` + 双向 Index-Only Scan 血缘 + 含输入侧数据处理作业的常数次批量聚合 + `latest_evaluation` & `evaluations`）；
  7. 新增 `GET /api/issues/{id}/assets`（`loadIssueForUser` 防越权 + 输入/产出精确矩阵，含 `model_preannotate` `params -> report.selected_model.candidate.{asset_id, version_id} -> preview_summary` 三级回退提取）；
  8. 新增 `POST /api/workspaces/{id}/assets/{assetId}/collaboration-issues`（在 `IssueService.Create` 事务内、严格位于 `AllocateIssueNumber` 之后执行 `LockAsset` 遵守全局锁序 `workspace -> asset` 并复核未归档；显式拦截 `done`/`closed` 终态；`enqueueSquadLeaderTask` 返回领队任务 ID 同步填至可空 `enqueued_task_id`；原子写 `InsertAssetIssueLocation` + `asset_audit`）；
  9. 补齐 `training_artifact_publish.go`、`data_processing.go`（含共用 `createDataJobRecord` 输入侧回写，同时覆盖人类 REST 与 MCP 入口）、`annotation.go`、`asset_zip_import.go`（`ConfirmAssetImportProposal`）的幂等 `InsertAssetIssueLocation` 回写；补齐 `training_service.go:783` 与 `data_processing.go:281-290` 等 `EventAssetChanged` 可选 `issue_id` 载荷及 `training_service.go:222` 的 `EventTrainingJobUpdated` 可选 `issue_id` 与 `status_changed` 载荷。
- **预计涉及文件清单**：
  - `server/migrations/730_*` .. `745_*`（`.up.sql` & `.down.sql`，共 32 文件）
  - `server/cmd/migrate/main.go`、`server/cmd/migrate/asset_workflow_migrations_test.go`（新增迁移护栏测试）
  - `server/pkg/db/queries/asset.sql`、`server/pkg/db/queries/asset_workflow.sql`（新建）及 `server/pkg/db/generated/*`
  - `server/pkg/agentpolicy/policy.go`、`server/pkg/agentpolicy/policy_test.go`
  - `server/internal/service/asset.go`、`server/internal/service/asset_workflow.go`（新建）、`server/internal/service/issue.go`、`server/internal/service/training_service.go`、`server/internal/service/training_artifact_publish.go`、`server/internal/service/data_processing.go`
  - `server/internal/handler/asset.go`、`server/internal/handler/asset_workflow.go`（新建）、`server/internal/handler/asset_zip_import.go`、`server/internal/handler/annotation.go`、`server/internal/handler/data_processing.go`、`server/cmd/server/router.go`
  - `server/internal/handler/asset_workflow_test.go`（新建，覆盖单元与 DB 集成测试）
- **必跑验证命令**：
  - `make sqlc`
  - `(cd server && go test -race ./cmd/migrate/... ./internal/service/... ./internal/handler/... ./pkg/agentpolicy/... ./pkg/mcptools/...)`
  - `make test`（含 PostgreSQL 集成测试，必测用例覆盖：① 16 个并发索引迁移与重跑护栏；② **B1 回归**：草稿编辑 `SaveVersion` 保留服务端托管 `kind='issue'` 绑定、超过 20 条托管绑定与历史工单硬删除后均不阻塞草稿编辑与新建版本；③ **H1 安全回归**：`mat_` 任务令牌调用 `/workflow`、`/collaboration-issues`、`/assets?issue_status=...` 均返回 403，且 `mat_` 调用 `/assets` 省略 `linked_issue_summary` 并强制执行 `kind`/`project_id` 边界；④ **H4 回归**：多工单资产按 `primary_issue` 筛选无误命中、`has_linked_issue=false`/`none` 精确匹配、`applied_filters` 全字符串值；⑤ **H5 回归**：并发归档与发起协作工单无死锁/409、`status=done/cancelled` 返回 400；⑥ **H6 回归**：`model_preannotate` `best_matching` 自动选模输入模型提取与源资产 `/workflow` 数据处理输入覆盖；⑦ `todo` 唤醒[单智能体与小队均返回 `enqueued_task_id`] vs `backlog` 停放[`null`]、`parent_issue_id` + `stage` 触发 `issue_child_event`）
  - `bash scripts/check-brand-leak.sh`
- **代码审查准出标准**：
  - 零外键、零级联、零非并发索引；`migrate_mul5999_index_retry_test.go` 100% 通过；
  - `EXPLAIN ANALYZE` 核验列表批量装配、双向血缘递归（第 1–3 跳上游与下游）与 `GET /api/issues/{id}/assets` 均命中索引且无 N+1 查询；
  - 全部 34 个既有 MCP 工具单测与 schema 校验零回归。

---

### M2：`/assets` 与 `/assets/[id]` 工单流转重构、D4 移除旧版训练面、5 语言 i18n 与前端单测

- **交付范围**：
  1. `packages/core/api/asset-schemas.ts`、`packages/core/api/client.ts`、`packages/core/assets/{types,queries,index}.ts`：扩展 Zod Schema（经 `parseWithFallback`，含 `evaluations` 与可空 `enqueued_task_id`）、扩展 `AssetFilters` 与 `assetQueryParams`（补齐 `limit` 与 5 个新增 camelCase→snake_case 参数映射）、扩展 `api.listAssets` 与 `assetListOptions` 支持 `limit` 透传、新增 `isManagedIssueLocation` 公共函数与畸形响应单测；
  2. 修改 `packages/views/assets/asset-form.tsx`（B1 前端闭环）：草稿编辑与 `newVersion=true` 初始化 `locations` 时过滤掉 `isManagedIssueLocation(l)`，彻底杜绝跨版本拷贝旧工单绑定及悬空引用 400；
  3. 重构 `packages/views/assets/assets-page.tsx`：数据集/模型 Tab、清单视图（默认 `limit=20`）+ 工单流转视图（`limit=60`，6 标准列 + 自定义状态 `status_category` 归列 + 折叠 `closed` + 分页窗口 UX 提示条）、默认 4 筛选 + 折叠更多筛选、统一 3-Tab「导入资产」弹窗（含管理员可选自动发布）、完整兼容既有 12 个 URL 参数；
  4. 重构 `packages/views/assets/asset-detail.tsx`：简洁页头 + 版本下拉 + 单一就绪态映射、唯一主动作「发起协作工单」弹窗（含推荐模板、默认智能体匹配、`todo`/`backlog` 触发预览、可选父工单 + Stage）、动态次动作、「更多」菜单（含人工快捷直通与资产管理）、**移除旧版 `AssetTrainingPanel` 挂载（D4）**、顶置「流转脉络条」（含截断提示与未来扩展占位）、双主 Tab（`文件与预览` 含模型 KPI 卡与草稿 3 合 1「添加文件」弹窗；`关联工单与流转记录`）、右侧「技术与审计详情」抽屉；
  5. 同步补全 5 语言 locale（`packages/views/locales/{en,zh-Hans,fr,ja,ko}/assets.json`）；
  6. 确认 Web 与 Desktop 既有路由零新增、零破坏。
- **预计涉及文件清单**：
  - `packages/core/api/asset-schemas.ts`、`packages/core/api/assets.test.ts`、`packages/core/api/client.ts`
  - `packages/core/assets/types.ts`、`packages/core/assets/queries.ts`、`packages/core/assets/index.ts`
  - `packages/views/assets/assets-page.tsx`、`packages/views/assets/asset-detail.tsx`、`packages/views/assets/asset-form.tsx`、`packages/views/assets/asset-readiness.ts`（新建）、`packages/views/assets/asset-flow-board.tsx`（新建）、`packages/views/assets/asset-lineage-strip.tsx`（新建）、`packages/views/assets/asset-collab-issue-dialog.tsx`（新建）、`packages/views/assets/asset-tech-drawer.tsx`（新建）、`packages/views/assets/asset-unified-import-dialog.tsx`（新建）、`packages/views/assets/asset-add-file-dialog.tsx`（新建）、`packages/views/assets/asset-workflow-tab.tsx`（新建）
  - `packages/views/assets/assets.test.tsx`、`packages/views/assets/asset-workflow.test.tsx`（新建）
  - `packages/views/locales/{en,zh-Hans,fr,ja,ko}/assets.json`
- **必跑验证命令**：
  - `pnpm typecheck`
  - `pnpm lint`
  - `pnpm test`（重点覆盖 `assets.test.ts`、`assets.test.tsx`、`asset-workflow.test.tsx`、`parity.test.ts`，必含 `assetQueryParams` 5 参数 + `limit` 映射单测与 `AssetFormDialog` 剥离服务端托管工单绑定回归测试）
  - `pnpm --filter ./apps/web build`（Next.js 生产构建校验）
  - `bash scripts/check-brand-leak.sh`
- **代码审查准出标准**：
  - `packages/views/` 零 `next/*`、零 `react-router-dom`、零 Store 定义、零 `as T` 强转；
  - `asset-detail.tsx` 不再挂载 `AssetTrainingPanel`，且未删除任何 `packages/core/api/asset-training*` 兼容层；
  - 5 语言 `parity.test.ts` 100% 通过且 0 品牌泄露。

---

### M3：`/issues/[id]` 关联资产卡（D5）、WebSocket 实时联动、端到端与真实浏览器挂图验收

- **交付范围**：
  1. 新增 `IssueLinkedAssetsCard` 组件并接入 `packages/views/issues/components/issue-detail.tsx` 右侧属性栏（及 `peek` 轻量条），补齐 `packages/core/issues/queries.ts` 的 `issueAssetsOptions`；
  2. 补齐 5 语言 locale（`packages/views/locales/{en,zh-Hans,fr,ja,ko}/issues.json`）；
  3. 扩展 `packages/core/api/training-schemas.ts`（`TrainingJobUpdatedSchema` 增补可选 `issue_id` 与 `status_changed`）；
  4. 增强 `packages/core/realtime/use-realtime-sync.ts`（将 `asset:changed` 与 `data_job:updated` 迁出 `refreshMap` 纳入 `specificEvents` 并改 `ws.on` 消费 payload；`onTrainingJobUpdated` 支持服务端 `status_changed` + 模块级冷缓存 `Map<jobId, status>` 兜底；按 4.2 节矩阵接入全部事件精细化防抖刷新，并补全 Vitest 单测覆盖冷缓存与无刷新风暴场景）；
  5. 补充 Playwright E2E 与真实浏览器交互挂图验收，确认 Web 与 Desktop 表现一致、零控制台报错、零回归。
- **预计涉及文件清单**：
  - `packages/core/api/training-schemas.ts`、`packages/core/issues/queries.ts`、`packages/core/realtime/use-realtime-sync.ts`、`packages/core/realtime/asset-workflow-sync.test.ts`（新建）
  - `packages/views/issues/components/issue-linked-assets-card.tsx`（新建）、`packages/views/issues/components/issue-linked-assets-card.test.tsx`（新建）、`packages/views/issues/components/issue-detail.tsx`
  - `packages/views/locales/{en,zh-Hans,fr,ja,ko}/issues.json`
  - `e2e/asset-workflow-redesign.spec.ts`（新建）
- **必跑验证命令**：
  - `make check`（Go + 前端综合校验）
  - `pnpm exec playwright test e2e/asset-workflow-redesign.spec.ts`
  - `bash scripts/check-brand-leak.sh`
- **M3 真实浏览器点击与挂图验收清单（必须逐项截图归档）**：
  1. **验收项 1（`/assets` 清单视图 + 筛选 + 旧书签兼容）**：打开 `/assets`，核实默认 4 筛选、类型 Tab 切换、展开/收起「更多筛选」、访问带旧参数 URL（如 `?kind=dataset&review=approved`）自动回填无报错；截图 1。
  2. **验收项 2（`/assets` 工单流转视图 + 自定义状态归列）**：切换至「工单流转视图」，核实 6 列完整呈现、分页窗口提示条可见、创建 1 个自定义 `started` 状态工单后对应资产正确落入「进行中」列并显示自定义状态徽标；截图 2。
  3. **验收项 3（统一「导入资产」3-Tab 弹窗）**：点击 `+ 导入资产`，依次切过 3 个 Tab，勾选自动发布完成 1 次图片数据集导入并自动出现在列表；截图 3。
  4. **验收项 4（`/assets/[id]` 页头、版本切换、D4 验证、流转脉络条与技术抽屉）**：进入数据集与模型详情页，核实旧版 `AssetTrainingPanel` 已消失、切换 `?version=` 版本号正常、流转脉络条点击上下游节点与工单 Pill 跳转正确、右侧「技术详情」抽屉完整展示三套原始状态/`manifest_digest`/收据/评估上下文；截图 4、5。
  5. **验收项 5（发起协作工单 D1 & D3 + B1 草稿/建版回归）**：在详情页点击「发起协作工单」，分别创建 1 条 `todo` 独立工单与 1 条 `backlog` 挂载父工单 + `stage=2` 的子工单，核实自动写入 `asset_location`、提示 Toast 可一键跳工单；随后对草稿资产执行编辑保存及对已绑定工单版本执行「新建版本」，核实草稿绑定不被抹除、新版本不继承旧版本工单绑定；截图 6。
  6. **验收项 6（`/issues/[id]` 关联资产卡 D5 + 实时双向联动）**：进入新建工单详情页，核实右侧「关联资产卡」正确展示输入资产（以及训练/标注完成后展示产出资产）且与正文下方 `<ChatProposals>` 共存互不冲突；在工单页将状态由 `todo` 改为 `in_review`，切回或双标签页观察 `/assets` 流转视图对应资产卡片无需手动刷新即实时移至「审核中」列；截图 7、8。
  7. **验收项 7（人工快捷直通与 5 语言检查）**：在数据集详情点击「更多 ▾」分别验证人工数据处理、标注工作台、新版 GPU 训练弹窗均可正常打开；切换语言至英文与中文核实无缺失 key、无品牌禁用词、控制台零 Error。

---

## 8. 风险点与回滚策略

| 风险项 | 等级 | 触发场景与影响 | 缓解措施 | 回滚策略 |
| --- | --- | --- | --- | --- |
| **1. `/assets` 列表工单聚合查询性能与跨页看板边界** | 高 | ① 单工作区存在上万资产与多源关联表时，工单筛选可能触发大表连接；② 未筛选的流转视图按 `asset.updated_at DESC` 取 `limit=60`，超过 60 项后的较早资产产生阻塞工单时不会自动浮到首页 | 1. M1 先落盘 **16 个**并发索引（`730`–`745`），所有 `WHERE` 严格以 `workspace_id` 为前导列，上游血缘走 `idx_asset_relation_version_source`；<br>2. 默认路径采用“先分页 20 条资产 → 1 次批量 SQL 聚合”防 N+1；按主工单筛选走 `DISTINCT ON (asset_id)` CTE；<br>3. 流转视图显式展示分页窗口提示并引导点击顶部工单状态筛选（走后端全库精确分页）；Phase 2 按需增设 `sort=workflow_updated_desc` | `linked_issue_summary` 为严格可选扩展字段；极端异常时可通过配置开关临时关闭列表工单摘要装配（前端经 `parseWithFallback` 自动安全降级显示“未关联工单”），不影响资产目录读写 |
| **2. 服务端托管 `asset_location(kind='issue')` 与草稿编辑 / 新建版本冲突** | 高 | 草稿编辑清空全部 location、新建版本拷贝旧版工单绑定、超过 20 条上限或工单硬删除导致 `ValidateAssetLocationReference` 报 400 | 1. 前后端统一托管谓词 `kind='issue' AND description LIKE 'input:%'/'output:%'`；<br>2. `DeleteAssetDraftLocations` 排除托管行，`SaveVersion` 剥离客户端托管行并将 20 条上限与引用校验仅限于用户声明位置；<br>3. `AssetFormDialog` 编辑与新建版本过滤托管绑定；<br>4. 唯一部分索引 `732` 保障 `InsertAssetIssueLocation` 幂等防重 | 托管过滤规则完全向后兼容，无数据破坏；若需排查原始绑定，所有行仍可在右侧技术抽屉与数据库只读审阅 |
| **3. Layer-4 跨工单信息泄露与并发锁序死锁** | 高 | ① `/api/workspaces/{id}/assets/*` 若未挂 `TaskPolicyGuard`，`mat_` 令牌可能越权访问 `/workflow` 或列表工单摘要；② 发起协作工单时若先锁 `asset` 再锁 `workspace` 会与 `SaveVersion`/`Archive` 产生 AB-BA 死锁 | 1. `/assets` 路由组补挂 `TaskPolicyGuard` + `policy.go:616` 禁止 `workflow`/`collaboration-issues` + `/workflow` 与 `/collaboration-issues` 强制 `RequireHumanActor` + `/assets` 对非人类令牌拒绝工单筛选并省略 `linked_issue_summary`；<br>2. `LockAsset` 严格排在 `AllocateIssueNumber` 之后，全系统统一 `workspace -> asset` 锁序并拦截 `done`/`closed` 终态 | 路由守卫与 handler 拒绝策略均为无状态代码变更，可独立快速回滚；安全测试在 CI 强守卫 |
| **4. 工作区自定义状态重命名 / 归档导致流转视图错列** | 中 | 管理员修改/归档自定义状态，客户端缓存旧状态目录或后端回传未知 `status_category` | 1. 服务端始终同时返回 `status` 与 `status_category`；<br>2. 前端流转视图按内置 7 键精确映射 + 自定义状态按 `status_category` 通用回退；<br>3. `issue_status:changed` WebSocket 事件自动刷新目录缓存 | 无需回滚迁移；若某自定义状态无法解析，前端兜底归入 `待规划 / 待办`（`unstarted`）并在卡片展示原始 key，绝不白屏或丢卡 |
| **5. 双视图与新增筛选的 URL 状态 / 旧版 Desktop 契约兼容** | 中 | 用户带旧书签访问、切筛选沿用旧 `cursor` 报 400，或 `applied_filters` 写入非字符串导致旧 Desktop `z.record(z.string(), z.string())` 校验失败 | 1. 保留原 12 个 URL 参数名与解析语义；筛选变更即清空 `cursor`；<br>2. 后端强制 `AssetFilters` 全部新增字段为 `string` 且仅非空写入 `applied_filters` | 回滚仅需还原 `assets-page.tsx` 前端代码；后端对未知/缺省新增参数与旧版 Desktop 100% 向下兼容 |
| **6. 移除 `AssetTrainingPanel`（D4）后需核查历史旧训练记录** | 中 | 历史项目仍存在旧版 `asset_training_run` 或 `asset_training_approval` 记录需审计排查 | 1. 底层表、REST 接口（`/asset-training/*`、`/training-approval`）与评估表（`asset_evaluation`）全部保留；<br>2. 模型评估指标与上下文继续在详情 KPI 卡与「技术详情」抽屉展示 | 如极特殊场景需临时恢复展示，仅需在 `asset-detail.tsx` 恢复 1 行 `<AssetTrainingPanel />` 挂载（前端单行回滚，零数据库变更） |
| **7. 「发起协作工单」重复提交或误唤醒智能体** | 中 | 用户双击提交产生重复工单，或误将未准备好数据集以 `todo` 立即唤醒训练智能体 | 1. 提交按钮带 `isPending` 禁用态，且复用 `IssueService.Create` 活跃重复工单检测（`allow_duplicate=false` 返回 409）；<br>2. 弹窗集成 `POST /api/issues/preview-trigger` 实时明示是否会立即启动智能体；<br>3. 非 `approved` 数据集选训练模板时醒目提示建议使用 `backlog` | 独立新路由 `/collaboration-issues`，发现缺陷可直接隐藏前端弹窗入口回退至通用工单创建，已创建工单与 `asset_location` 数据均为标准结构无需清理 |
| **8. WebSocket 实时联动引发请求风暴或冷缓存漏刷新** | 中 | ① GPU 训练每秒上报指标/日志或 `task:message` 流式回复误触发资产刷新；② 用户未打开 `/training` 时冷缓存导致训练状态跃迁漏刷 | 1. 后端在 `EventTrainingJobUpdated` 下发 `status_changed` 与 `issue_id`，前端辅以模块级 `Map<jobId, status>` 冷缓存兜底，仅状态跃迁或终态触发活跃刷新；<br>2. 将 `asset:changed` 与 `data_job:updated` 迁出 `refreshMap` 纳入 `specificEvents` 做 payload 定向失效；<br>3. `task:message` 保持隔离，全部跨资源刷新采用 `refetchType: "active"` + 防抖合并 | 单个 `use-realtime-sync.ts` 文件级回滚即可关闭跨资源联动，用户仍可手动刷新页面，零数据影响 |
| **9. `CREATE [UNIQUE] INDEX CONCURRENTLY` 迁移中断遗留 `INVALID` 索引** | 低 | 生产部署中迁移进程被抢占，PostgreSQL 留下 `INVALID` 索引导致后续重试跳过 | 全部 **16 个**并发索引迁移（`730`–`745`）均严格登记到 `server/cmd/migrate/main.go` 的 `concurrentIndexCleanups`（严禁登记 `concurrentDownIndexCleanups`），重试前自动清理无效索引并重建；且通过 `migrate_mul5999_index_retry_test.go` CI 强校验 | 每个索引迁移配备独立单语句 `DROP INDEX CONCURRENTLY IF EXISTS` 的 `.down.sql`，可零锁表安全回滚 |
