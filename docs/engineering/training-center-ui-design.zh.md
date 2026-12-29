# 模型训练中心设计与开发方案

> 范围：基于分支 `feat/builtin-annotation-assets-v2`、基线提交 `258ef094811db9651d7d44f79e25c66169d84396` 的只读代码核验，以及只读原型 `aimodel-training-center-proto-20261229.html`。本文把已存在的契约、拟议 UI/实现和待所有者确认项分开记录。原型中的节点、数字、任务、耗时和哈希均为演示数据，不构成产品或 API 契约。
>
> 设计中平台地址统一写作 `http://<platform-host>:23000`。界面新增文案遵循现有产品术语及五语言 parity 规范。

## 1. 背景、目标与边界

### 1.1 背景与痛点

训练能力已经有工作区级控制面：数据集资格查询、配方预检、提案和确认/取消、Worker 心跳与调度、执行指标/日志上报、产物验证及模型资产发布。现有训练页把作业列表和单个作业详情放在同一组件中，列表只显示状态筛选、少量字段和下一页，详情把指标、日志、产物连续堆叠；Worker 管理则藏在系统设置中。用户需要在 Chat 提案、数据集详情和设置之间切换，难以形成统一的训练任务工作流。

原型提出中心页、四张 KPI 卡、任务多维筛选、节点卡片、新建训练抽屉和三栏详情 Tab。其示例状态和内容只作为交互方向。真实数据能力以代码和 API 为准，差异列在后文。

### 1.2 目标

- 在工作区 `/[workspaceSlug]/training` 统一呈现训练任务和算力节点，提供到 `/[workspaceSlug]/training/[id]` 的稳定详情深链接。
- 不做数据库迁移，优先复用现有训练控制面、React Query、实时事件、资产、工单和 Worker 接入能力。
- 保持 Chat 提案卡、数据集详情训练入口、系统设置训练节点入口可用，并让它们跳转或同步到同一中心状态。
- 让数据集资格、CPU/GPU 匹配、排队条件、预检结果、危险操作和产物完整性在操作发生的位置可见。
- 修复训练曲线长期空白问题，同时保留数据库中已有的历史指标与外部动态指标。

### 1.3 非目标

- 不改训练执行算法、Worker 协议、数据模型或数据库结构，不增加迁移。
- 不把前端当前加载页数伪装成全工作区统计，也不把页内搜索描述成全局搜索。
- 不重做资产审批、资产下载授权、工单模板或 Chat 提案审批策略。
- 不承诺不存在的训练报告下载 API、训练任务附件 API、服务器侧搜索字段或 Worker 资源推荐字段。

## 2. 基线核验与契约差异

### 2.1 已存在的 UI 与路由

- `TrainingPage` 当前根据 `jobId` 在列表和详情间切换。列表只调用状态筛选、显示卡片式行和 cursor 下一页；详情已展示状态/进度、数据集、模型、取消操作、提案卡、失败信息、指标、日志和产物。[`packages/views/training/training-page.tsx:87-145`]
- Chat 提案区按 `chat_session_id` / `issue_id` 查询并过滤 `proposed` 或有待处理取消提案的任务，随后复用 `TrainingProposalCards`。[`packages/views/chat/components/chat-proposals.tsx:155-160,224-230,397`; `packages/views/training/training-proposal-card.tsx:156-162`]
- 数据集详情在手动工具区挂载 `DatasetTrainingDialog`，资产协作工单入口使用 `AssetCollabIssueDialog`。[`packages/views/assets/asset-detail.tsx:263-273,367-373`]
- 系统设置已挂载 `TrainingWorkersTab`，它提供 Worker 注册/令牌轮换/排空/恢复/吊销、硬件详情、接入历史和 onboarding 弹窗。[`packages/views/settings/components/settings-page.tsx:145-153`; `packages/views/settings/components/training-workers-tab.tsx:50-67,133-209`]
- Web 已注册工作区训练列表和详情路由。Desktop 已注册 `training` 与 `training/:id`，并将详情参数传给共享 `TrainingPage`。路径工厂和侧栏也已有训练入口。[`apps/web/app/[workspaceSlug]/(dashboard)/training/page.tsx:1-3`; `apps/web/app/[workspaceSlug]/(dashboard)/training/[id]/page.tsx:1-7`; `apps/desktop/src/renderer/src/routes.tsx:72-75,161-168`; `packages/core/paths/paths.ts:32-35`; `packages/views/layout/app-sidebar.tsx:157-164`]
- `training` 已列入工作区路由图标和保留 slug。新增页应保留当前路由段，不增加重定向才能访问的替代深链接。[`packages/core/paths/route-icons.ts:96-103`; `packages/core/paths/reserved-slugs.ts:140`]

### 2.2 基线、建议与待决定事项

| 主题 | 基线事实 | 拟议变更 | 待决定或限制 |
| --- | --- | --- | --- |
| 页面入口 | 训练中心已有工作区路由和侧栏项，节点设置入口独立存在。 | 中心页提供任务/节点 Tab；设置入口打开同一节点管理视图或保留为该视图的入口。 | 系统设置是否继续保留独立完整节点页，见第 10 节。 |
| 列表筛选 | `ListTrainingJobs` 可过滤 status、project、dataset version、chat session、issue，按 created_at/id cursor 分页。没有 `q`、设备类型、来源参数，也没有 total/count 字段。[`server/internal/handler/training.go:419-490`; `server/pkg/db/queries/training_job.sql:15-23`] | 可在已加载页做明确标注的临时过滤；全局搜索/筛选需添加零迁移查询参数及 SQL 条件。 | 推荐为搜索和设备/来源筛选增加最小后端查询能力，不能让加载页搜索冒充全局搜索。 |
| KPI | 列表响应是 `{items,next_cursor}`，缺少汇总计数；默认 limit 为 50，后端允许显式 1–1000。[`server/internal/handler/training.go:428-490,676-687`; `packages/core/api/training-schemas.ts:117-124`] | KPI 计数定义见 3.2，并要求计数来源准确且标出范围。 | 推荐增加只读汇总响应或向列表响应加汇总字段，无需迁移；否则只能显示已加载页计数并明确标注。 |
| 设备/来源 | Job schema 有 `recipe.resources.device_type`、`created_by_type`；列表 SQL 不按它们过滤。[`packages/core/api/training-schemas.ts:35,60-73`; `server/pkg/db/queries/training_job.sql:15-23`] | 后端筛选设备与来源；行内可用已有字段呈现。 | 仅前端过滤已加载页不能满足全量筛选。 |
| Worker 推荐 | Worker list 提供 state、heartbeat、hardware、GPU/CPU 数、槽位和缓存；预检给匹配 Worker 数、资源估算、warning/errors。没有独立推荐 API。[`packages/core/api/training-schemas.ts:93-115`] | 根据近 60 秒心跳有效的 active Worker 计算默认 CPU/GPU 与资源建议，最终以 Preflight 为准。 | 推荐逻辑留在前端，服务端继续做权威校验。 |
| CPU 默认 | `defaultTrainingRecipe` 默认 GPU 1；proposal 编辑器的 CPU 值回退为 4；执行器 CPU `cpu_count` 缺省为 4。CPU 模式的 `cpu_count` 允许 1–64（默认 4 核），且 `gpu_count = 0`。GPU 模式的 `gpu_count` 允许 1–8。资源互斥约束以 `TrainingRecipeSchema` 为准。[`packages/core/api/training-schemas.ts:34-45`; `packages/views/training/training-proposal-card.tsx:18-29`; `deploy/training-worker/training-image/entrypoint.py:64-83`] | 新建抽屉在无匹配在线 GPU 时默认 CPU 4 核，并提示预计耗时更长；保留 GPU 显式选择和无节点排队说明。 | 这是中心页的新交互默认值，不是现有数据集入口默认值。 |
| `auto_queue` | 通用创建客户端将 `auto_queue` 固定为 false，通用 handler 拒绝 true；数据集版本训练 endpoint 可接受 true。提案后再调用 confirm 也能排队。[`packages/core/api/client.ts:1133-1139`; `server/internal/handler/training.go:340-342,360-416`] | 对“仅保存提案”和“确认后直接入队”分开确认；推荐统一采用先创建提案、再显式 confirm 的两步语义，避免两个 endpoint 分流。 | 若采用 `auto_queue:true` 快捷提交，只能走数据集版本 endpoint，并须清晰确认；全局抽屉没有通用直接入队 endpoint。 |
| 幂等 | `operation_id` 重复时服务端先做预检；相同 op 只有 recipe digest、创建人和 project 相同才返回已有任务。配方变化返回冲突，但同配方下没有比较 title、来源关联或 auto_queue。[`server/internal/service/training_service.go:265-305`] | 网络重试复用同一 operation_id；用户改变任意提交意图或字段时生成新 operation_id。 | 若需要服务端保证所有字段等同，建议收紧重复请求比较规则，不需迁移。 |
| 产物/报告 | Job detail 内含 result.outputs、metrics、report、artifacts_complete 和输出资产 ID；没有 job 专用的用户下载端点。训练报告当前作为 Job result 的结构化字段返回。[`server/internal/service/training_service.go:204-220`; `packages/core/api/training-schemas.ts:51-72`] | best.onnx 使用已存在的模型资产文件列表及受控下载流程；配方快照只读。 | report 文件的独立下载不是现有能力；直接下载范围见第 10 节。 |
| 工单 | 创建训练提案可带 `issue_id` / `chat_session_id`。产出发布会为已关联的 issue 建资产位置。资产协作工单创建接口以 asset/version 为上下文，未提供写回既有 training job `issue_id` 的动作。[`packages/core/api/training-schemas.ts:237-240`; `server/internal/service/training_service.go:265-270`; `server/internal/service/training_artifact_publish.go:278-288`; `packages/views/assets/asset-collab-issue-dialog.tsx:211-222`] | 从产出模型资产打开现有下游工单入口，并展示资产血缘。 | “工单关联训练任务”若要求 Job 的 `issue_id` 可回写，需要最小后端增量；现有资产关联不能被描述为 Job 外键。 |

## 3. 信息架构与主要交互

### 3.1 统一页头与主 Tab

中心页页头固定包含“模型训练中心”标题、可点击实时算力胶囊和“新建训练”按钮。算力胶囊从同一 `trainingKeys.workers(wsId)` 缓存派生在线节点数、CPU/GPU 概况和已占用槽位，点击切到算力节点 Tab。Worker query 当前 active 状态每 15 秒轮询。[`packages/core/api/training-queries.ts:9-23`]

主 Tab 为“训练任务”和“算力节点”。使用可访问的 tablist/tab/tabpanel 语义、键盘方向导航、选中态和 URL 不变的局部切换。任务详情保持独立深链接，不把主 Tab 状态编码到任务 ID。

### 3.2 训练任务列表与四张可点击 KPI 卡

四卡定义为全工作区、跨分页统计，且独立于搜索和当前筛选：

1. **待确认提案**：`status = proposed`。
2. **执行中 / 排队**：`queued`、`claimed`、`preparing`、`running`、`uploading`、`cancelling`。卡片可用副文案拆分队列和执行中数，但总数定义稳定。
3. **已完成**：`status = succeeded`。
4. **异常失败**：`status = failed`。`cancelled` 不计入失败。

点击卡片将对应状态条件加入筛选，再次点击取消该条件。选中状态可识别且有 `aria-pressed`。这四个卡片不能以当前 50 条或已加载页计数冒充全量数字。建议后端提供 workspace 范围的四类汇总，或在 list 响应中附统计。若暂不做该增量，卡片应标注“已加载 X 条”并只作为当前数据视图，或不展示全量 KPI 数字。

工具栏提供：

- 搜索任务标题、数据集名/版本、模型规格、关联工单标识和 Worker 名称。
- 状态筛选，覆盖服务端枚举 `proposed/queued/claimed/preparing/running/uploading/succeeded/failed/cancelling/cancelled`。
- 计算设备 CPU/GPU；来源人工/智能体提案，对应 recipe 设备与 `created_by_type`。
- 可选数据集、项目、Worker、工单上下文筛选。筛选条件改变时重置 cursor。

`GET /api/workspaces/{workspaceId}/training/jobs` 当前接受 status、project_id、dataset_version_id、chat_session_id、issue_id、cursor、limit；查询没有文本、设备、来源参数。现有前端支持的字段仅在 `TrainingJobFilters` 定义中，UI 当前只提交 status/cursor。[`packages/core/api/training-schemas.ts:237-240`; `packages/core/api/client.ts:1113-1117`; `packages/views/training/training-page.tsx:91-111`]

因此，产品级全局搜索和多维筛选建议由后端接受 `q`、`device_type`、`created_by_type`，并在 SQL 中对标题/关联显示字段及配方 JSON 做受限查询。若先做纯前端版本，必须只搜索当前已加载页，在控件旁标明范围并避免叫“全局搜索”。分页仍由服务端 cursor 负责，默认 page limit 50；提供明确的下一页/加载更多、当前页范围和筛选清空入口。不能每次切页重复展示旧任务或把 cursor 作为筛选条件保留。

高密度列表列建议为：任务标题/来源、状态/阶段和 epoch 进度、数据集版本/任务类型、模型、CPU/GPU 与 Worker、最佳可用核心指标、更新时间、上下文菜单。行点击进入详情；菜单操作按状态显示：打开数据集、复制任务 ID、查看/处理提案、取消可取消任务、打开输出资产、从失败任务复制配方。保留取消请求提案的独立提示，不能把它和任务状态 `proposed` 混为一类。

列表需覆盖首次加载骨架、加载下一页状态、空工作区、无筛选结果、请求错误及重试。错误态保留现有结果；无匹配结果提供清除筛选操作。分页底部不遮挡键盘焦点。

### 3.3 算力节点 Tab

将现有 `TrainingWorkersTab` 作为节点数据和管理行为的单一来源，抽取成训练域共享视图，系统设置和中心页共用同一组件与 query key。不要另建 Worker store 或并行 API query。管理者权限仍由现有 owner/admin 检查控制，普通成员只读 Worker 状态。节点卡片展现 node_name、状态、近 60 秒心跳在线判断、硬件、可用显存/磁盘（仅后端允许返回时）、占用/并发槽位、标签、预训练缓存、近期错误和按权限显示的 drain/resume/revoke/rotate 操作。[`packages/views/settings/components/training-workers-tab.tsx:46-55,133-165`; `server/internal/handler/training.go:118-126,154-183`; `server/internal/handler/training_worker.go:54-103`]

复用 `TrainingWorkerOnboardingDialog` 及 onboarding 历史、SSH/命令方式、进度步骤、失败恢复、命令一次性展示和取消确认；中心页不另造接入流程。[`packages/views/training/training-worker-onboarding-dialog.tsx:591-610` 及同文件 565-589]

只有工作区 `owner` 或 `admin` 可以调用 `GET /api/workspaces/{workspaceId}/training/workers/onboarding/config`。前端按 `trainingWorkerOnboardingConfigOptions(wsId, administrator)` 门控查询。普通成员禁用该查询并隐藏页顶“平台离线产物就绪”状态条，避免 HTTP 403。后端 wire JSON 返回两个 snake_case 布尔字段 `offline_bundles_available` 和 `pretrained_weights_available`，经 `TrainingWorkerOnboardingConfigSchema` transform 后，状态条读取 camelCase 字段 `offlineBundlesAvailable` 和 `pretrainedWeightsAvailable`。当前契约没有各镜像包分别的大小、数量、版本或逐项就绪状态，因此不显示原型里的具体容量、镜像拆分和权重数量；若这些信息成为上线要求，再考虑只读 config 增量。[`server/cmd/server/router.go:1885-1887`、`server/internal/handler/training_onboarding.go:21-25`、`packages/core/api/training-queries.ts:40-83` 和 `packages/core/api/training-schemas.ts:222-235`]

Worker 状态以一个 `trainingWorkersOptions` 响应为准。新注册、轮换、状态操作、onboarding 成功/取消后沿用 mutation 失效规则；onboarding list 在 active/pending 期间按既有间隔轮询。[`packages/core/api/training-mutations.ts:23-64`; `packages/core/api/training-queries.ts:40-83`]

### 3.4 新建训练抽屉

入口在统一页头，抽屉适配窄视口并保持表单可滚动。建议步骤如下：

1. **选择数据集版本**：调用 `listTrainingDatasets` 并支持 cursor 翻页；显示名称、版本、样本数、类别、任务类型、发布/验证/审核状态。当前 list 的 `eligible` 要求 published、verified、approved、有效 manifest digest 和非空 classes；`blocking_reasons` 可包含 `not_published`、`not_verified`、`not_approved`、`manifest_missing`、`classes_missing`。只允许选择 `eligible=true` 的版本，不自行推断原因。[`packages/core/api/client.ts:1051-1055`; `packages/core/api/training-schemas.ts:86-90`; `server/internal/service/training_recipe.go:193-233`]
2. **模型与超参**：模型选项来自 `trainingCapabilities`，配方通过 `TrainingRecipeSchema` 校验。表单至少包括 model_spec、epochs、batch、imgsz、optimizer、seed、learning rate、workers、split、timeout；高级项折叠但仍可访问。计算资源使用整数。CPU 模式的 `cpu_count` 允许 1–64（默认 4 核），且 `gpu_count = 0`。GPU 模式的 `gpu_count` 允许 1–8。前后端的资源范围和模式互斥校验须与该 Schema 一致。[`packages/core/api/training-schemas.ts:15-45`]
3. **自动建议计算设备**：读取在线 Worker hardware，优先建议能匹配当前 recipe 的在线设备/剩余槽位，再调用 Preflight 验证。GPU 与 CPU 可显式切换，切换时同步更新资源字段，清除另一模式不适用的值，并按 `TrainingRecipeSchema` 校验互斥约束。没有匹配在线 GPU 时建议 CPU 4 核并显示 CPU 耗时较长的提示；用户仍可显式选择 GPU，看到无匹配节点/将排队提示后继续。预检的 `matching_workers` 是匹配数量，不能包装成后端推荐值。[`packages/core/api/training-schemas.ts:93-115`; `packages/views/training/training-proposal-card.tsx:137-144`]
4. **实时 Preflight**：字段有效后以短 debounce 对当前完整 recipe 调用 `trainingPreflight`；每次编辑使旧结果失效。显示规范化 recipe、匹配节点数、GPU memory/CPU count、disk、timeout、warnings/errors。正在预检或结果对应旧 recipe 时禁用提交；errors 阻止保存。现有入口是显式点击 Preflight，新建抽屉的自动 debounce 属于 UI 增量。[`packages/core/api/client.ts:1109-1112`; `packages/core/api/training-schemas.ts:110-115`]

当前分支在初始基线之后快进的 HEAD 还为数据集不合格的 Preflight 增加 HTTP 409 结构化 `{error, code, reasons}`。`ApiError.body` 目前类型为 `unknown`，前端没有训练专用的 409 reasons schema。实现应安全解析这些结构化原因并与 `blocking_reasons` 合并去重；不要只显示通用异常，也不要把新的 409 字段写成成功响应 `TrainingPreflightSchema` 已包含字段。[`server/internal/handler/training.go:717-722`; `server/internal/service/training_recipe.go:64-95,118-155`; `packages/core/api/client.ts:605-615,1017-1023`]
5. **明确提交意图**：分别呈现“保存为待确认提案”和“确认并排队”。后一项执行前展示配方、目标设备、匹配节点/无节点排队和将进入调度队列的确认。通用 `/api/workspaces/{workspaceId}/training/jobs` 当前只创建提案；若沿用二步方案，创建后用 `/api/workspaces/{workspaceId}/training/jobs/{jobId}/confirm` 显式确认。数据集版本接口 `POST /api/workspaces/{workspaceId}/datasets/{assetId}/versions/{versionId}/training` 支持 `auto_queue=true`，但全局 UI 的“立即排队”只能用该 endpoint。不得在 UI 上展示未经确认的隐式自动排队。[`packages/core/api/client.ts:1127-1139`; `server/internal/handler/training.go:321-416`]

`operation_id` 在一次提交和相同网络重试中保持不变。任一会改变提交内容或操作意图的编辑（包括 recipe、标题、关联上下文、是否直接排队）都创建新 ID。当前服务端基于 operation_id 查重，但同配方的重复请求并不比较所有上下文字段；因此 UI 必须负责变更时轮换 ID。建议实现测试精确覆盖相同重试返回同一 job、recipe 改动使用新 ID、同 recipe 但 auto_queue/上下文意图变化也使用新 ID。[`packages/views/assets/dataset-training-dialog.tsx:37-52,57-70`; `server/internal/service/training_service.go:290-305`]

### 3.5 任务详情

详情路由为 `/[workspaceSlug]/training/[id]`，复用现有 `TrainingPage` 查询和 `TrainingProposalCard`，支持在 Web/桌面直接打开 URL。

**执行概览四栏**：状态/阶段/epoch 进度与更新时间；数据集版本/类别/审核信息；模型/任务类型/只读配方摘要；计算设备/资源/Worker/节点状态。字段来自 Job detail、同一 Worker query 和 recipe，字段缺失时显示中性占位。

**右上操作按状态自适应**：`proposed` 展示确认/驳回提案；`queued` 和实际可取消状态展示取消；`running`、`preparing` 等显示取消并保护重复提交；`succeeded` 显示产出资产和下游工单入口；`failed` 显示复制配方并打开新建抽屉预填。所有操作遵循 server-first 与版本冲突刷新，不在客户端先假删任务。现有取消允许状态集合在 [`packages/views/training/training-page.tsx:17-18`]，Job action 包括 confirm/dismiss/cancel。[`packages/views/training/training-page.tsx:17-18,129-143`; `packages/core/api/client.ts:1127-1131`]

当有训练提案或待处理取消提案时，复用 `TrainingProposalCard` 的提案/取消决策、可编辑配方、Preflight 和冲突刷新行为，不复制一份状态机。[`packages/views/training/training-proposal-card.tsx:85-109,119-149`]

失败诊断结构化呈现 `error_code`、可读 `error_message`、warning、阶段和建议动作；不把未知错误码映射成虚构诊断。按钮跳到日志 Tab 并聚焦第一条匹配错误的日志。重新训练以原 job 的 recipe 只读复制为初值，生成新 operation_id。

详情使用三个子 Tab：

- **监控与指标**：状态/进度和可用指标摘要；按任务类型稳定顺序显示曲线。保留未知历史指标动态发现能力。
- **运行日志**：关键字搜索、级别过滤、复制当前过滤结果、错误定位和“仅保留最新 2000 行”说明。当前 query 从 `after_seq` 增量追加并截取末尾 2000 条，`truncated` 表示更早记录已被截断；不是后端分页查询任意历史日志。[`packages/core/api/training-queries.ts:7,103-111`; `packages/views/training/training-page.tsx:122-125`]
- **产物与配方**：显示输出相对路径、role、size、SHA-256；`best.onnx` 状态以成功状态、`artifacts_complete` 和输出记录共同验证。显示 output asset/version 血缘与只读 recipe snapshot。当前服务端验证上传报告中的输出 size/SHA 与上传记录相符，并要求至少一个 role=weights 的 ONNX 文件；当前 Python 产物清单写出 `weights/best.onnx`。[`server/internal/service/training_artifact_publish.go:110-170`; `deploy/training-worker/training-image/entrypoint.py:155-181,238-273`]

产出资产下载走受控资产流程：先查询产出资产版本文件，再调用已有 `mintAssetDownload` 获取短时受控 download_path，不从 result.outputs 拼接对象存储 URL。已有路由是版本文件列表、POST mint download、受控 signed-content；客户端有 URL/path/query 校验。[`server/cmd/server/router.go:1857-1873`; `packages/core/api/client.ts:3300-3319,3387-3401`]

报告目前作为 Job result 的结构化 JSON 返回。页面 `safeReportUrl` 兼容检查 result.report 中可能出现的 `report_url`/`url`，但当前执行器 `TRAINING_REPORT.json` 没有 report_url 字段，Job schema 也没有专用报告下载字段。因此不要承诺“查看报告”按钮必然有目标；建议先在 Tab 内只读展示 report 内容和文件清单。独立报告文件下载作为后端可选增量决策。[`packages/views/training/training-page.tsx:60-68,120-141`; `packages/core/api/training-schemas.ts:51-58`; `deploy/training-worker/training-image/entrypoint.py:155-181`]

## 4. 指标对照与曲线规则

### 4.1 现有键名冲突

训练页现在硬编码曲线名 `train/loss`、`val/loss`、`test/loss`、`metrics/mAP50(B)`、`metrics/mAP50-95(B)`、`metrics/mAP50(M)`、`lr/pg0`。[`packages/views/training/training-page.tsx:134`]

当前容器 `on_epoch_end` 读取 `trainer.metrics`，只对 `normalize_metric_key` 识别出的数字值上报，split 固定为 `val`，metric name 为归一化值。normalize 仅接受 mAP50/mAP50-95 的 box/mask 键及 precision/recall；不接受 loss 或 lr 键。[`deploy/training-worker/training-image/entrypoint.py:223-237,277-285`]

映射如下：

| 原始 Ultralytics 键 | 容器上报键 | 说明 |
| --- | --- | --- |
| `metrics/mAP50(B)` / `metrics/mAP50` | `map50` | box 检测 AP50 |
| `metrics/mAP50-95(B)` / `metrics/mAP50-95` / `metrics/mAP50_95` | `map50_95` | box 检测 AP50:95 |
| `metrics/mAP50(M)` | `mask_map50` | mask 分割 AP50 |
| `metrics/mAP50-95(M)` | `mask_map50_95` | mask 分割 AP50:95 |
| `metrics/precision(B)` 或 `(M)` | `precision` | box/mask 原始别名被合并，容器无法从该键区分两种语义 |
| `metrics/recall(B)` 或 `(M)` | `recall` | box/mask 原始别名被合并，容器无法从该键区分两种语义 |

此外，`normalize_metrics` 遍历结果字典并将别名写入同一规范键；若输入同时含 box 与 mask precision/recall，后写值覆盖先写值，当前代码没有优先级保证。epoch 回调对排序后的同名别名也会生成同一 epoch/sequence 计算位置附近的上报记录。不能把 `precision` / `recall` 伪装成始终表示 box 或 mask。[`deploy/training-worker/training-image/entrypoint.py:230-234,265-294`; `deploy/training-worker/training-image/test_entrypoint.py:104-106`]

### 4.2 显示映射优先级与回退

建议 UI 按 canonical key 读曲线，同时兼容旧库/外部 producer：

1. 先按 `task_type` 选择稳定的指标集合与顺序。`yolo_detect`：`map50_95`、`map50`、`precision`、`recall`；`yolo_seg`：`mask_map50_95`、`mask_map50`、box `map50_95`、box `map50`，再显示 precision/recall 并标记“box/mask 语义由 producer 合并，无法区分”。
2. 每个 canonical metric 先用精确 canonical name；没有时再查已知 legacy 别名，例如 `metrics/mAP50(B)` → `map50`、`metrics/mAP50-95(B)` → `map50_95`、mask 同理。不要让 alias 与 canonical 在同一图重复绘制。
3. 多个 alias 同时映射一个 canonical key 时，确定性优先级为 canonical key > 带 task 对应后缀的键 > 无后缀别名；同一优先级按原始名称排序并记录诊断提示。不要按事件到达顺序覆盖。
4. key 缺失或没有有限数值时，对该图显示“尚无此指标”，同时动态列出当前任务收到的其他数值指标；不要展示空白网格冒充曲线已可用。
5. `train/loss`、`val/loss`、`test/loss`、`lr/pg0` 继续作为历史/外部动态 key 保留并可绘制，但**不是当前容器上报契约**。现容器只发 normalized validator metrics，未发现 loss/lr 上报调用。UI 现有测试中的 loss 点是合成测试数据，不能证明生产有输出。[`packages/views/training/training-page.test.tsx:28-42`; `deploy/training-worker/training-image/entrypoint.py:223-237,277-294`]
6. 最小后端/Worker 可选改进是在 metric key 中保留 box/mask precision/recall 两套独立 canonical 名称；这改变当前指标约定但不需要数据库迁移（metric_name 是字符串）。在确定后统一更新 worker normalizer、测试和图表。未获决策前 UI 必须诚实呈现 merged semantics。

`trainingMetricsOptions` 每 5 秒拉取 `after_seq` 增量并按 sequence 合并。页面应保留有限值过滤和最多 500 点抽样，处理一个点、常量值、空数据、迟到和乱序点；指标 key 顺序固定为 detect/seg 两种 recipe 的稳定顺序，额外 key 按名称排序。[`packages/core/api/training-queries.ts:94-101`; `packages/views/training/training-page.tsx:28-57`]

## 5. API、Schema、Query 与事件映射

下表均为当前代码已注册或客户端实际调用的契约。工作区 API 根为 `/api/workspaces/{workspaceId}`。新增能力明确标作可选增量，不应作为现有端点使用。

| 前端 API 方法 | HTTP 路径及参数 | Schema / Query | 当前用途与边界 |
| --- | --- | --- | --- |
| `trainingCapabilities` | `GET /api/workspaces/{workspaceId}/training/capabilities` | `TrainingCapabilitiesSchema` | frameworks/task_types/models/recipe_schema/limits。 |
| `listTrainingDatasets` | `GET /api/workspaces/{workspaceId}/training/datasets?limit=100[&cursor=&project_id=]` | `TrainingDatasetsSchema`; `trainingKeys.datasets(wsId)` | eligible 与 blocking_reasons；无限分页。 |
| `listTrainingWorkers`, `getTrainingWorker` | `GET /api/workspaces/{workspaceId}/training/workers`; `GET /api/workspaces/{workspaceId}/training/workers/{workerId}` | `TrainingWorkersSchema`, `TrainingWorkerSchema`; workers/worker keys | 列表每 15 秒轮询，单 worker 当前按 heartbeat 新鲜度轮询。 |
| onboarding config/list/get/create/cancel | `GET /api/workspaces/{workspaceId}/training/workers/onboarding/config`; `GET/POST /api/workspaces/{workspaceId}/training/workers/onboarding`; `GET /api/workspaces/{workspaceId}/training/workers/onboarding/{id}`; `POST /api/workspaces/{workspaceId}/training/workers/onboarding/{id}/cancel` | `TrainingWorkerOnboardingConfigSchema`、onboarding/list schemas；config/onboardings/onboarding keys | 仅工作区 `owner` 或 `admin` 可读写。config 查询须按 `trainingWorkerOnboardingConfigOptions(wsId, administrator)` 门控，字段转换见第 3.3 节。create body 字段由 client 转 snake_case，含 `mode`、目标、labels、并发和接入表单数据。活动 onboarding 依状态轮询。 |
| Worker register/rotate/action | `POST /api/workspaces/{workspaceId}/training/workers`; `POST /api/workspaces/{workspaceId}/training/workers/{id}/rotate-token`; `POST /api/workspaces/{workspaceId}/training/workers/{id}/drain` 或 `POST /api/workspaces/{workspaceId}/training/workers/{id}/revoke` | Worker credential/worker schemas; workers key | `resume` 映射到 drain path 并发 `{action:"resume"}`；凭据只在 mutation 回调短暂展示，不能进入 query cache。 |
| `trainingPreflight` | `POST /api/workspaces/{workspaceId}/training/preflight`，body `{recipe}` | `TrainingRecipeSchema`, `TrainingPreflightSchema` | 给规范化配方、warnings/errors、资源估算和匹配节点数。 |
| `listTrainingJobs` | `GET /api/workspaces/{workspaceId}/training/jobs?status=&project_id=&dataset_version_id=&chat_session_id=&issue_id=&cursor=&limit=` | `TrainingJobFilters`; `TrainingJobsSchema`; `trainingKeys.list(wsId,filters)` | 仅上述参数；没有 q/device/source/total。每一组 filters 独立 query key。 |
| `getTrainingJob` | `GET /api/workspaces/{workspaceId}/training/jobs/{jobId}` | `TrainingJobSchema`; `trainingKeys.detail(wsId,id)` | 详情返回 dataset、关联 ID、状态、recipe、error、result、输出资产 ID。 |
| `trainingMetrics`, `trainingLogs` | `GET /api/workspaces/{workspaceId}/training/jobs/{jobId}/metrics?after_seq=&limit=1000`; `GET /api/workspaces/{workspaceId}/training/jobs/{jobId}/logs?after_seq=&limit=1000` | Metrics/Logs schemas; `trainingKeys.sequence(wsId,id,kind)` | query 以 5 秒间隔增量读取；日志合并后只保留最新 2000 行。 |
| `trainingJobAction` | `POST /api/workspaces/{workspaceId}/training/jobs/{jobId}/{confirm\|dismiss\|cancel}` | `TrainingConfirmInput`; detail 更新、jobs prefix invalidate | confirm 接受 version 和可选 recipe/digest；cancel 支持 reason。成功写 detail cache 并失效 jobs。 |
| `decideTrainingCancellation` | `POST /api/workspaces/{workspaceId}/training/jobs/{jobId}/cancel-proposals/{proposalId}/{confirm\|reject}`，body `{version}` | `TrainingJobSchema`; detail 更新、jobs invalidate | 处理取消提案，不等于任务提案状态。 |
| `createTrainingProposal` | `POST /api/workspaces/{workspaceId}/training/jobs`，body 含 recipe/title/operation_id/issue_id/chat_session_id；客户端强制 `auto_queue:false` | `TrainingProposalInput`, `TrainingJobSchema`; jobs invalidate | 创建待确认 proposal。虽 request 类型有 `auto_queue`，这个 wrapper 不允许通过它直接入队。 |
| `createDatasetTraining` | `POST /api/workspaces/{workspaceId}/datasets/{assetId}/versions/{versionId}/training`，body recipe/title/operation_id/上下文/auto_queue | 同 proposal schema; jobs invalidate | 还会验证 recipe dataset version 与 URL 一致；此路由支持明确 auto_queue。 |
| 资产/工单客户端 | asset file list `GET /api/workspaces/{workspaceId}/assets/{assetId}/versions/{versionId}/files?cursor=&limit=&role=&path_prefix=&q=`；mint `POST /api/workspaces/{workspaceId}/assets/{assetId}/versions/{versionId}/files/{fileId}/download`；工单 `POST /api/workspaces/{workspaceId}/assets/{assetId}/collaboration-issues` | `AssetFileSchema`、`AssetDownloadSchema`、`CreateAssetCollaborationIssueResponseSchema` | 受控下载返回合法 signed-content path；工单 body 按 asset/version、标题、模板等建立上下文。 |

训练 schema 核心位置：recipe/status/job/result/metric/log/dataset/worker/preflight 为 `packages/core/api/training-schemas.ts:10-124`；Worker onboarding/config 为 `packages/core/api/training-schemas.ts:127-235`；filters/proposal/confirm/worker registration 和 realtime payload 为 `packages/core/api/training-schemas.ts:237-247`。所有成功的客户端训练响应都经过 `trainingResponse` 的 `parseWithFallback`。[`packages/core/api/client.ts:1041-1045`]

Query keys 与更新规则：`trainingKeys` 将工作区 ID、列表筛选、job detail、metric/log sequence 分开；普通 Worker 列表 15 秒轮询，metrics/logs 活跃时 5 秒轮询，日志保留最新 2000 行。[`packages/core/api/training-queries.ts:7-23,85-112`]

- `training_job:updated` 先解析 `TrainingJobUpdatedSchema`，按版本防止旧事件覆盖 detail/list cache，patch 进度/状态/epoch/sequence；状态变更或终态使 detail 与所有活动 jobs list 失效；last_metric_seq / last_log_seq 超前时失效对应 sequence query。[`packages/core/realtime/use-realtime-sync.ts:326-409`; 订阅 `:1327-1329`]
- 任务进入终态或上下文状态变化时，现有训练事件还会刷新资产工作流；这支持已存在的资产联动，不等于 Worker 列表拥有实时事件。[`packages/core/realtime/use-realtime-sync.ts:355-397`]
- `asset:changed` 按 asset_id/issue_id 失效资产 workflow、资产列表/详情及 issue assets；不更新 training job detail，也不替代 `training_job:updated`。[`packages/core/realtime/use-realtime-sync.ts:251-270,1296,1317-1320`]
- 创建任务、confirm/dismiss/cancel、取消决策使 jobs query 失效或写 detail cache；Worker action 使 workers key 失效；onboarding 成功/取消更新单条 onboarding 并使 onboarding list/workers keys 失效。[`packages/core/api/training-mutations.ts:6-54`]

### 5.1 `ListTrainingJobs` 精确查询能力

handler 只解析 status、project_id、cursor、dataset_version_id、chat_session_id、issue_id，默认 limit 50。sqlc 查询按 workspace 隔离、可选匹配这些字段、created_at/id 倒序分页。status 只做长度校验；SQL 不含设备/source/json 搜索。前端 interface 允许 limit，但当前 TrainingPage 不传，最终默认 50。[`server/internal/handler/training.go:419-490`; `server/pkg/db/queries/training_job.sql:15-23`; `packages/views/training/training-page.tsx:91-111`]

最小无迁移后端增量建议：在同一 list handler/SQL 中增加 `q`、`device_type`、`created_by_type`，并可返回 status summary/counts。其余查询继续使用现有列/recipe JSON 与现有分页。搜索字段需确认 issue identifier 和 worker node_name 是否通过受控 join 或有限批量映射获得，不能假装都存于当前 row。该增量不改变 DB schema。

## 6. 工单、受控下载与流程兼容

### 6.1 训练创建和取消流程

- 训练 proposal 创建会在服务端跑一次预检，按 operation_id 查已有 job；若新建，默认 `proposed`。通用创建 handler 拒绝 `auto_queue=true`。数据集版本创建走独立 endpoint，可立即创建 queued 状态；confirm/dismiss/cancel 都是版本化 POST action。[`server/internal/handler/training.go:321-416,519-570`; `server/internal/service/training_service.go:274-354`]
- 通用提案支持 `issue_id` / `chat_session_id`，服务端核验关联资源在同工作区/项目；这为 Chat/工单来源保留上下文。数据集详情当前只传 recipe/title/operation_id，不带关联工单。[`server/internal/service/training_service.go:282-328`; `packages/views/assets/dataset-training-dialog.tsx:91-94`]
- 取消活动任务与“有人建议取消”是两种流程。已有 `pending_cancel_proposal` 的 accept/reject API 与 TrainingProposalCard UI，详情须显著区分。[`packages/core/api/client.ts:1130-1131`; `packages/views/training/training-proposal-card.tsx:148`]

### 6.2 产物、报告和下载现状

Worker 用 execution credential 上传产物 session/parts/complete；服务端校验 report、manifest、size/SHA、输出声明和 ONNX role，成功后生成模型资产版本，关系包含从 dataset derived_from 及可选 base model fine_tuned_from。[`server/cmd/server/router.go:1605-1612`; `server/internal/service/training_artifact_publish.go:110-170,270-320`]

Job detail 的 result 已包含产物相对路径、role、size、SHA256、报告 JSON、指标与 `artifacts_complete`，且 job 顶层包含 output_asset_id/output_version_id。没有专用的 job artifact list/download/report endpoint。模型资产文件下载可用现有受控流程；报告仅作 detail result 数据，不能把未知 report URL 当成契约。[`server/internal/service/training_service.go:130-163,204-220`; `packages/core/api/training-schemas.ts:51-72`; `packages/core/api/client.ts:3387-3401`]

### 6.3 工单入口和关联语义

成功任务的输出模型资产可直接打开现有资产详情，沿用它的下游协作工单入口。创建 API 当前传 assetId/versionId 和工单模板字段，返回 issue；它不接收 training_job_id，也不会写回 Job 的 issue_id。已有 Job issue_id 的情况会在模型资产产出时建立 asset issue location。[`packages/views/assets/asset-detail.tsx:275-280,367-373`; `packages/views/assets/asset-collab-issue-dialog.tsx:211-222`; `server/internal/service/training_artifact_publish.go:278-288`]

建议 M2 先复用资产详情的下游工单流程，并在详情中明确“从产出模型资产创建”，保留资产血缘链。如果所有者要求创建后直接把工单反向挂到训练任务，应增加一个校验同工作区的最小后端关联动作或明确的创建参数；不能把资产到工单关系说成 Job `issue_id` 已更新。

## 7. 代码拆分、样式、无障碍与文案

### 7.1 建议的文件边界

保留 `packages/views/training/training-page.tsx` 为路由级组合器和页头；把数据逻辑与展示拆为可独立测试的小组件：

- `training-center-header.tsx`：标题、Worker 实时算力胶囊、新建入口。
- `training-center-tabs.tsx`：任务/节点主 Tab 与 URL 无关的本地选择。
- `training-jobs-tab.tsx`、`training-job-kpis.tsx`、`training-job-filters.tsx`、`training-job-list.tsx`、`training-job-row.tsx`：筛选状态、统计、分页、行操作。
- `training-create-drawer.tsx`：数据集资格、recipe 编辑、设备推荐、实时 Preflight、提交意图确认和 operation_id 生命周期。
- `training-workers-tab.tsx`、`training-worker-card.tsx`、`training-offline-readiness.tsx`：将现有 settings 节点视图抽到训练域后由中心页与设置页共用；`training-worker-onboarding-dialog.tsx` 继续作为唯一接入流程。
- `training-job-detail.tsx`、`training-job-overview.tsx`、`training-job-metrics-tab.tsx`、`training-job-logs-tab.tsx`、`training-job-artifacts-tab.tsx`：详情展示；`TrainingProposalCard` 留在共用提案位置。
- `training-metric-catalog.ts`：canonical key、legacy alias、任务类型展示顺序与冲突判定的纯逻辑。测试与实现同目录。

Query/API contracts 留在 `packages/core/api/training-*.ts`；视图不定义 store、不引入 app router。若增加全局搜索/summary，更新 client、schema、query key 和 malformed response tests。

### 7.2 共享设计和无障碍

复用已有 Button/Dialog/Input 和语义 tokens，依赖只需指明现有 `@multica/ui` 包。沿用 `--text-caption`、`--text-body`、`--text-title-sm` 等 role-named typography token 以及语义表面/边框/危险色，不引入一次性色值或 Tailwind 默认字号梯度。[`packages/ui/styles/tokens.css:93-121,154,256`; 仓库 `AGENTS.md` Web/Desktop UI Rules]

状态不能只靠颜色表达，包含文字、图标或形状；表格在窄宽度明确横向滚动或切换为可读卡片。每个图表有标题与可读摘要，空值有说明。Tab/筛选/菜单/抽屉支持键盘操作和焦点恢复；操作按钮有对象和动作组成的 accessible name；预检状态/errors 用 `role=status/alert`；确认危险操作前说明结果。

### 7.3 五语言 key 与 parity

新增 key 先加英文 source，再同步 `en/fr/ja/ko/zh-Hans` 五份 `training.json`，并运行 `packages/views/locales/parity.test.ts`。现有 parity 测试比较 locale namespace 与双向 key 集合，并按 plural 规则检查无效 `_one`。[`packages/views/locales/parity.test.ts:56-110`; 五份文件均为 `packages/views/locales/{en,fr,ja,ko,zh-Hans}/training.json`]

建议按 `center.*`、`jobs.*`、`workers.*`、`create.*`、`detail.*`、`metrics.*`、`logs.*`、`artifacts.*`、`errors.*` 分类新增 key；避免重复标题和操作说明。中文文案用常见产品概念译法、全角中文标点，英文技术枚举和 API 标识按代码原样展示；产品可见文本不得带项目品牌。locale 变更同时检查五份语义、插值和状态词一致。

## 8. 里程碑与验收标准

### M1：列表、新建、节点融合与曲线修复

包括统一页头/两个主 Tab、四卡统计契约、任务列表/筛选/分页、单一 Worker 数据源和 onboarding 复用、新建抽屉、实时 Preflight、幂等 UI、指标 canonical 映射。若全局搜索和统计后端增量未获批准，则相应 UI 必须受限并明示范围。

### M2：详情三 Tab、日志、复制配方和下游工单

包括详情四栏、状态操作、提案/取消建议、失败诊断、监控与动态指标、2000 行日志搜索筛选复制、产物校验/受控模型下载/只读配方，以及从输出资产发起下游工单。将工单与 Job 的反向关联列作单独决策，不将其埋入 M2 假设。

### 8.1 可验证 AC

- **AC1**：Web/Desktop 均可打开工作区训练列表和 `/[workspaceSlug]/training/[id]`；页头标题、算力胶囊和新建按钮可用；任务/节点 Tab 键盘可操作。侧栏和旧入口不断链。
- **AC2**：四张 KPI 可点击并切换对应 filter；统计定义符合 3.2，准确来源是全 workspace 汇总或明确显示已加载范围。取消任务不计失败，cancel proposal 不计 proposed。
- **AC3**：列表可筛选状态/设备/来源并搜索规定 haystack；若后端未扩展则结果范围明确限制于已加载页。分页按 cursor，改变筛选清空 cursor；加载/空/无匹配/错误/重试均覆盖。
- **AC4**：节点 Tab 与设置共享同一 workers/onboarding query；节点状态、硬件和管理员操作正确；接入复用同一个 onboarding dialog。仅 `owner` 或 `admin` 启用 `trainingWorkerOnboardingConfigOptions(wsId, administrator)` 并读取转换后的两个布尔值。普通成员不发起 config 请求且不显示离线就绪条。
- **AC5**：新建抽屉来自 `listTrainingDatasets`，eligible 可选、ineligible 显示 blocking_reasons；recipe 遵循 schema 范围；设备推荐来源在线 Worker hardware，CPU/GPU 切换后自动更新资源输入。CPU 模式的 `cpu_count` 允许 1–64（默认 4 核），且 `gpu_count = 0`。GPU 模式的 `gpu_count` 允许 1–8。测试覆盖边界值、越界值和模式互斥约束，前后端校验与 `TrainingRecipeSchema` 一致。
- **AC6**：Preflight 对当前 recipe 返回匹配数/估算/warnings/errors；旧结果不允许提交；无匹配在线 GPU 时默认 CPU 4 核、`gpu_count = 0` 并提示耗时。显式切换到 GPU 后，仅对通过第 3.4 节范围与互斥校验的配方发起预检，无匹配节点时显示排队语义。保存提案和确认入队是两个明示操作。
- **AC7**：同一 operation_id 和完全相同提交的网络重试返回同一 job；编辑配方或提交意图生成新 operation_id；修改 recipe 复用旧 ID 时服务端冲突显示刷新/重试指导。
- **AC8**：详情四栏字段来自 Job/Worker/recipe；状态操作与后端允许状态相符；proposal/cancel proposal 复用 TrainingProposalCard；失败错误码、消息、日志定位和复制配方可用。
- **AC9**：`yolo_detect` / `yolo_seg` 曲线顺序稳定；规范键和 legacy alias 不重复；canonical 优先级可复现；缺失值明确呈现；loss/lr 历史或外部键仍可发现；box/mask precision/recall 合并语义不被误标。
- **AC10**：日志搜索、级别过滤和复制应用于 UI 当前保留的记录；保留上限严格为最新 2000 行且 truncated 文案含义准确；定位失败日志后焦点到达匹配行。
- **AC11**：成功输出仅在 artifacts_complete 且 best.onnx 输出通过现有服务端校验时标为校验成功；SHA-256、模型资产血缘和受控下载一致；recipe snapshot 只读；报告不依赖不存在的 URL/端点。
- **AC12**：由训练中心、Chat 提案、数据集详情和系统设置入口访问时使用同一 job/Worker cache；Web/Desktop 深链接和返回导航覆盖。新增 i18n key 在五 locale parity 通过，品牌/凭据扫描无违规。

## 9. 实现验收测试矩阵

| 范围 | 后续实现要跑的检查 | 覆盖重点 |
| --- | --- | --- |
| 纯逻辑单测 | training metric catalog、recipe/operation helper、KPI 分类、Worker 在线/推荐、日志保留/搜索 helper | alias 优先级、冲突、缺失、非有限值、detect/seg 顺序、active+心跳边界、2000/2001 行。 |
| API/Query 单测 | `training-schemas.test.ts`、`training-client.test.ts`、training query/mutation tests | 精确方法/path/query/body、`parseWithFallback` malformed response、query key 隔离、成功失效范围、proposal 与 dataset auto_queue 区分。 |
| 视图测试 | 新增组件 colocated tests，延续 `training-page.test.tsx`、proposal/worker/dialog tests | 四卡、筛选与 cursor 重置、加载态、抽屉当前 recipe 预检、重复重试 operation_id、状态动作、worker single-source、日志复制与焦点、产物 URL 受控校验。 |
| 实时事件测试 | `packages/core/realtime/training-events.test.ts` 与 asset change tests | job version 防旧事件、list/detail patch、sequence invalidate、终态资产刷新、asset change 不误当 job update。 |
| Worker 指标测试 | `deploy/training-worker/training-image/test_entrypoint.py` | 当前只有六个规范指标上报；loss/lr 不属于现容器契约；box/mask mAP mapping 与 precision/recall collision 诊断。 |
| 静态工程检查 | `pnpm typecheck`、训练相关 Vitest、五 locale parity、`git diff --check` | 类型、边界契约、文案 key 和格式。实现更改后按仓库规则扩大需要的测试。 |
| 真实浏览器路径 | Playwright Web 和 Desktop | 训练列表 → 新建 → 预检 → 保存/确认 → 深链详情；节点 Tab → onboarding 查看；Chat 提案、数据集详情、设置旧入口；窄屏、键盘焦点和刷新恢复。 |
| 安全文案/产物扫描 | CI 静态检查 | 禁止品牌出现在用户态文案、禁止落入凭据/密码/token 内容、地址只用指定占位形式；报告中不输出命中内容。 |

上述为后续实现验收计划。本次只读核验和文档自检没有运行产品单测、类型检查、浏览器测试或实现验收。

## 10. 待所有者确认（推荐与权衡）

1. **系统设置入口**：推荐保留系统设置中的“训练算力节点”条目，但改为打开/定位到统一中心的算力节点视图；若设置页技术上必须嵌入，则嵌同一个共享组件。保留入口减少迁移成本，代价是双入口需共享 query/cache 和测试。
2. **全量筛选和 KPI**：推荐批准零迁移的 list query `q/device_type/created_by_type` 与全量 summary/counts 增量。优点是搜索和四卡有准确工作区语义，SQL 继续读现有数据；代价是增加 handler/query/schema/client 和查询测试。若暂缓，只能标清当前已加载页范围，产品价值会降低。
3. **工单和下载范围**：推荐 M2 先复用模型资产受控下载与资产下游工单入口，不新增 job 附件或 report 下载 API。优点是授权沿用现有流程；限制是新建下游工单不会回写 training job 的 `issue_id`，报告只读展示。若要求反向关联/报告文件下载，再批准零迁移 endpoint/schema 改动。
4. **直接入队语义**：推荐中心抽屉统一先保存提案，再以明确 confirm action 入队，不用 `auto_queue` 快捷提交。优点是沿用通用 proposal flow 且和 Chat 审核语义一致；代价是多一步确认。若选一步入队，需仅走 dataset-version route 并复核确认文案与幂等边界。
5. **分阶段或一次交付**：推荐按 M1/M2 两阶段合并。M1 验证列表、Worker 单一数据源和指标契约，M2 再接入详情、产物/工单和日志体验；代价是短期列表深链体验仍依赖现详情。一次交付减少中间态，但详情和可选后端增量同时扩大回归面。

## 11. 本次核验记录

### 11.1 证据索引

- 主页面、提案、节点、数据集入口：`packages/views/training/training-page.tsx`、`training-proposal-card.tsx`、`training-worker-onboarding-dialog.tsx`、`packages/views/settings/components/training-workers-tab.tsx`、`packages/views/assets/dataset-training-dialog.tsx`。
- 资产工单入口：`packages/views/assets/asset-collab-issue-dialog.tsx`、`asset-detail.tsx`。
- API 与缓存/事件：`packages/core/api/client.ts:1041-1139`、`packages/core/api/training-schemas.ts:10-247`、`packages/core/api/training-queries.ts:7-112`、`packages/core/api/training-mutations.ts:6-65`、`packages/core/realtime/use-realtime-sync.ts:251-270,326-409,1296-1329`。
- Handler/路由/查询：`server/internal/handler/training.go:29-693`、`training_worker.go`、`training_onboarding.go`；真实注册位于 `server/cmd/server/router.go:1587-1613,1800-1814,1844-1873,1884-1891`；ListTrainingJobs SQL 位于 `server/pkg/db/queries/training_job.sql:15-23`。
- Worker 当前指标实际键名：`deploy/training-worker/training-image/entrypoint.py:223-237,265-294`，现有映射测试 `deploy/training-worker/training-image/test_entrypoint.py:104-106`。
- 五 locale/parity：`packages/views/locales/{en,fr,ja,ko,zh-Hans}/training.json` 与 `packages/views/locales/parity.test.ts:56-110`。
- 只读原型为 `aimodel-training-center-proto-20261229.html`。它是静态交互参考，示例数据不代表线上结果。

### 11.2 本次范围与遗留风险

本文只记录设计和源码核验，没有修改业务源码、迁移、API、locale 或测试。当前目录的最终唯一新增文件应为本文档。全量 summary/search/source/device 后端增量、box/mask precision/recall 指标拆分、报告文件下载、job-to-issue 反向关联均未被现有契约覆盖，是否纳入实现由第 10 节所有者选项决定。

初始核验时分支 HEAD 与指定基线一致，且 `git status --short` 为空。本文完成期间共享分支 reflog 记录了一次外部 fast-forward，HEAD 变为 `4b67753a50b4c144699f669b816352b9f6e8541d`。该提交变更训练数据集 task type 归一化和不合格 Preflight 的结构化 409 reasons，未改变本方案关于任务 list query 缺少全局搜索/汇总、Worker/产物/工单端点边界的判断；这些提交不是本文任务所作，也没有被修改或回退。本文将原始 258 基线事实与这一共享工作区后续变化明确区分。

文档创建后的自检命令及结果、行数、文件状态和分支/HEAD 由交付回报列出，不能将计划中的实现测试描述为本次已通过。
