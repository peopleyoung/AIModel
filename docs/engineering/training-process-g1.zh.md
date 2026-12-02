# 训练业务流程与 G1 目标审核

2026-12-02，完成[任务 08](../../.scratch/business-ontology-training-squad/issues/08-training-process-g1-objectives.md)当前范围。流程拥有独立持久身份，引用已有小队、成员岗位和运行；没有复制聊天、运行、预标注或训练服务的执行状态机。后续 G2 及训练、评测、上线能力仍由对应工单接入。

## 固定上下文与审核

创建流程固定已发布且有效的本体版本、消费契约及摘要、已有成员的岗位绑定修订和消费摘要。流程保存目标、业务范围、成功标准、评测口径、责任人和修订原因。活动流程继续使用创建时的岗位修订，新岗位修订不会静默替换旧流程；当前岗位撤销、本体批准失效、成员或责任人不可用均会阻止推进。

G1 复用已有阶段审核服务和工作区审核人配置。请求保存确切证据，批准要求当前认证人员具有 G1 资格、确认确切内容、填写理由并提交预期事件序号。未配置合格人员、拒绝、退回、撤销、资格失效或过期均不能放行。审核自请求起 30 天到期，不因批准而自动续期；智能体和任务凭据不能审批或修改审核条件。

目标、范围、成功标准或评测口径变化生成新摘要，使相关批准失效；名称和责任人属于元数据，修订保留原批准，但当前责任人的工作区资格仍需复核。修订和审核事件追加保存，原证据不重写。G1 仅将业务阶段推进至数据准备，不授予数据使用、训练或生产变更权限。

## 运行关联与可信边界

人可以关联此小队固定成员岗位的已有排队运行；关联该运行的 issue 后，同一 issue 后续运行自动继承流程身份、固定目标和岗位上下文。跨工作区、跨小队、其他流程已有占用及已启动运行均不能借关联改写业务身份。

实际领取、启动和受授权工具调用均从持久关联解析流程，复核当前 G1、本体及岗位资格。客户端或模型提供的流程 ID 不作为授权。没有有效 G1 的领取使用已有 deferred 机制等待，五秒后重试，不永久失败或立即自激发通知；其他排队工作仍可被领取。已领取运行遇到目标变化时，启动和工具调用被拒绝，不能将新目标静默写入旧领取。

创建、修订、审核和运行关联均使用固定操作身份。完全相同的重试复用结果，改变参数复用操作 ID 得到冲突；修订另有 expected_revision 并发保护。工作区锁串行业务变化；运行关联遵循任务先、工作区后的锁顺序，与真实启动路径一致。

## 接口与共享界面

以下路径均以 `/api/workspaces/{id}/training-processes` 为前缀：

| 路径 | 用途 |
| --- | --- |
| `GET /`、`POST /` | 分页列表和创建流程 |
| `GET /{processId}` | 当前阶段、责任人、固定上下文、等待原因及运行 |
| `GET /{processId}/revisions`、`POST /{processId}/revisions` | 分页修订历史及条件修订 |
| `GET /{processId}/reviews`、`POST /{processId}/reviews` | 分页审核历史及申请 G1 |
| `POST /{processId}/reviews/{reviewId}/decision` | 确切内容的人工结论 |
| `POST /{processId}/tasks` | 关联已有排队运行 |

Web 的 `apps/web/app/[workspaceSlug]/(dashboard)/ontology/page.tsx` 和 Desktop 的 `apps/desktop/src/renderer/src/routes.tsx` 原有业务本体入口均加载共享页面，页头新增训练流程锚点。共享视图可创建、修订、审核和查看历史、关联运行；保存失败保留输入及操作 ID。审核显示确切目标、固定本体/岗位、摘要、有效期和后果，必须显式确认。

服务器数据由 workspace-scoped TanStack Query 管理，状态轮询处理撤权和过期。core 统一通过 zod/parseWithFallback 解析响应，核对端点、流程及嵌套审核的工作区归属；未知阶段、契约和审核状态保守只读。en、zh-Hans、fr、ja、ko 均有文案，日期遵循界面语言，运行状态复用已有翻译。

## 迁移与恢复

迁移 676–685 创建 `training_process`、`training_process_revision`、`training_process_task`、`training_process_issue` 及其操作身份索引。无外键或级联；每个索引各占一份单语句 `CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS` 迁移，登记 runner 的 INVALID 索引恢复钩子，四张表纳入工作区删除流程与清单。条件 DDL 使用 IF EXISTS/IF NOT EXISTS。

迁移已在当前 checkout 的受管开发数据库应用。首次 `make migrate-up` 的旧确保数据库步骤误用默认端口而失败；载入当前环境后执行 `go run ./cmd/migrate up` 成功应用至 685，没有另建数据库或重置数据。`make sqlc` 下载失败后使用已验证的仓库固定 v1.31.1 二进制生成，并检查生成结果。

中断索引构建后使用既有迁移 runner 重试，由登记钩子处理 INVALID 索引；不要仅凭索引名称存在判断恢复。已应用索引被外部破坏时，检查 `pg_index.indisvalid` 和重复身份，再按对应迁移的确切 DDL 修复，保留流程及审核历史。

## 验证记录

- 在业务 HTTP、core API 和共享组件边界先观察缺失能力的失败，再实现。业务测试使用真实测试数据库，经过候选审阅、G0 发布及岗位绑定。
- 最终相关后端 race 套件通过：`go test -race ./internal/handler -run '^Test(TrainingProcess|Ontology(RoleBinding|Publication|Behavior))' -count=1`，29.372 秒。覆盖 G1 未配置/拒绝/退回/撤销、批准后资格丢失和到期、机器及跨工作区拒绝、元数据与实质目标变化、幂等重试、关联参数冲突及并发修订。
- 真实 daemon 领取在 G1 前等待、通过后携带原岗位及目标；同 issue 后续运行自动继承；修改目标后真实启动及岗位工具读取被拒绝。
- root 类型检查 12/12、lint 9/9 通过。完整前端在六个工作区顺序执行，每个工作区最多两个 worker：Core 181 文件/2344 项，Views 486/6048，Web 35/279，Desktop 60/668，Docs 3/16，UI Lab 8/46，共 773 文件/9401 项通过。最终小幅审查修复后，Core 定向 5 项和 Views 两个文件 8 项（含中文 G1 控件）再次通过。
- Playwright Chromium 使用 TestApiClient 隔离设置和清理，通过真实认证 HTTP 与真实数据库完成材料登记、合成抽取结果接入、候选审阅、G0 发布、岗位绑定，再在真实共享页面创建流程、批准 G1、修改成功标准、验证失效及历史证据、刷新验证持久结果。仅外部抽取结果使用显式合成夹具，没有调用真实女娲模型。1280px/390px 截图已人工检查，窄屏无横向溢出，页面无脚本异常。
- 最终增量 Views 类型检查、Core/Views 受影响文件 eslint 均通过；最终浏览器复跑 1 项通过（20.5 秒）。`git diff --check` 通过。

### 完整检查的限制

已运行完整 Go regular race 套件；不能报告全绿。handler 的 `TestWorkspaceDeletionManifestCoversPublicSchema` 仍因开发库已有 13 张不属于本次任务的历史表未分类而失败，`missing=[]`，与任务 06/07 的交付记录一致。未分类表为 `model_execution`、`model_execution_event`、`training_access_denial`、`training_artifact`、`training_dataset`、`training_dataset_object`、`training_dataset_version`、`training_handoff`、`training_model_version`、`training_plan`、`training_plan_stage`、`training_project_policy_event`、`training_worker`。没有清理这些表或扩大删除权限。

企业微信 `TestRelayPublish_InboxWithNoHolderIsNoHolder` 在全量运行中超时相关失败，单独 race 复跑通过（6.938 秒），没有修改企业微信代码。regular 失败后另行执行完整 Go agent race 套件，通过（28.776 秒）。保留宿主 Node 22.23.1 与 Harness 要求 Node >=24.9.0 的版本提示。

浏览器验收使用 localhost 安全上下文；当前环境内网明文 HTTP 地址不能提供浏览器 crypto.randomUUID，现有操作身份交互需要 localhost 或 HTTPS。没有为此添加兼容层或修改环境配置。

本次未运行 Electron 应用、mobile、完整发布构建或真实模型/智能体 CLI/GPU/外部训练执行器，也未进行生产部署。Desktop 路由接线和类型检查通过，不能据此宣称 Electron 实机验收。

## 主智能体两轴审查

按单智能体要求，主智能体对基线 `6781c89b396ef54e1eeecb97830059712ef1d58b` 之后的本次 diff 及新增文件分别审查。

- **Standards**：检查包边界、服务器状态归属、schema 和未知状态、UUID/工作区授权、锁顺序、操作身份、并发索引、恢复及工作区删除、五种语言和控件契约。审查补上嵌套审核工作区/流程校验及回归测试，修正刷新文案、审核可访问名称、日期和运行状态本地化，无未解决的本次规范问题。
- **Spec**：对照任务 08 和父规格所列 User Stories，检查独立流程、固定本体/岗位、G1 人工边界、目标变化的精确失效、运行继承、等待原因、重复请求和 Web/Desktop 共享接线。没有将 G1 解释成训练或上线授权，没有扩展实现 G2+；真实外部集成和 Electron 验收限制如上。
