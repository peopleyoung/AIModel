# 本体行为的受授权工具映射（任务 07）

2026-12-02，实现 [任务 07](../../.scratch/business-ontology-training-squad/issues/07-authorized-behavior-tool-mapping.md)，基线为 `808d0b83c`。沿用任务 06 的已有成员、固定岗位与任务领取身份，没有新建业务智能体。本次开发和验证未部署或重启 23000 环境。

## 已交付的执行链

管理员在原岗位绑定表单中，将发布版本内的只读查询行为显式映射到 `multica.assets.search/v1`。行为必须属于岗位消费包、类型为 `query` 或 `查询`，且没有声明写入；其他行为继续显示能力缺口。映射随岗位修订保存，修改映射需要重新预览并保存新修订。

连接器实际调用现有 `AssetService.List`，不是模型提供的 URL、工具名称或生成代码。契约包含真实接口、输入输出转换、前置条件、只读与原子能力、幂等及回查方式。筛选参数为 search、kind、publication、format、framework、task_type、verification、review、tag、sort、cursor、limit；limit 为 1–100，缺省 20。工作区从可信任务取得，不接受工作区、项目、所有者或凭据覆盖。返回工作区共享目录的资产及版本元数据、实际筛选条件和下一页游标，不读取资产文件。

定义消费包仍然 `execution_enabled=false`，定义本身不授予执行权限。独立的 `multica-ontology-execution/v1` 策略固定映射、行为范围及连接器契约，并随 `task_id + attempt + dispatched_at` 写入运行记录。当前岗位修订、成员资格、G0 和固定版本仍须在调用时有效；同一领取身份不能静默更换映射。

## 可信边界与写入限制

业务入口从任务 token 的持久记录取得任务、智能体、工作区与运行所有者，在事务内再次验证 token 未过期、创建时间不早于当前 dispatch、任务状态、运行在线状态、成员与岗位资格、业务上下文及固定运行记录。模型提交的身份字段不能代替这些检查。

受绑定运行只发现和调用三个工具：`multica_get_role_view`、`multica_execute_behavior`、`multica_get_behavior_operation`。隐藏的原始工具即使直接指定名称也被 dispatcher 拒绝。通用业务 API 与原始资产助手有额外防线；真实业务路由在 Auth 后应用限制，包括插件路由。任务凭据只允许固定岗位读取、行为执行与操作回查，其他业务读写返回 `raw_business_api_disabled`。删除绑定或小队不会解除历史已固定任务凭据的限制。

守护进程在准备目录及集成前校验策略与领取身份，清除该次任务的自定义环境、MCP、外部连接、插件工具、仓库、项目资源及恢复指针，保留用户保存的智能体配置。受管 Harness 再次去除外部 MCP，按任务及 attempt 分离 home，只传最小环境和模型网关所需凭据，禁用 shell、文件及技能工具，并限制实际模型工具集合。这里交付的是受管运行时的工具与服务授权边界，**不是操作系统级隔离，也不防御已控制宿主进程的攻击者**。

`write_intent` 固定动作、主体、预期状态及修订、目标状态、review ID，并和参数摘要一起保存。本阶段没有注册任何真实业务写连接器：提交写意图会得到 `atomic_write_unavailable`，批准人员字段为空，任意甚至伪造的 review ID 都不能触发写入。没有透传人工 token、冒充人工身份或解除机器资产写限制。

后续具体业务工单必须在自己的可信写边界接入现有审核能力，复核真实批准人员的当前资格、确切参数与业务证据、主体状态及版本，然后使用原子条件写或实际隔离目标；同时记录发起智能体和批准人员。当前意图记录不等于已经实现这些业务批准检查，更不等于成功写入。只有先读后写的连接器仍不得启用自动写入。

## 操作身份与接口

以下路径以 `/api/workspaces/{id}/ontology` 为前缀：

| 接口 | 行为 |
| --- | --- |
| 既有岗位列表、预览及保存 | 增加 `behavior_mappings` 和独立 execution 策略 |
| `GET /role-consumer` | 返回当前领取的固定定义与执行策略 |
| `POST /behavior-operations` | 提交 operation_id、behavior_id、connector_version、parameters 及可选 write_intent |
| `GET /behavior-operations/{operationId}` | 在当前有效领取身份内回查持久结果 |

操作的唯一键是工作区、任务、attempt、dispatch 时间及 operation ID。同一身份与完全相同请求重试返回保存结果；复用 ID 修改参数得到 409。事务先锁任务，再锁工作区，与任务启动保持同一锁顺序，读取目录和保存结果在同一本地事务完成。并发重试只得到一个持久结果。

返回记录包括发起智能体、固定岗位及修订、本体版本和摘要、消费摘要、连接器、参数及请求摘要、操作和领取身份、完成时间、成功或受阻原因。响应上限为 768 KiB。超时是未知结果，先使用同一领取身份回查，再考虑以相同 ID 和参数重试；不能将工具接受或超时当作成功。领取失效或绑定撤销后不会为了回查而绕过当前授权；本阶段也没有人工历史操作查询界面。

Web 与 Desktop 使用原有共享组件和 API client。范围、只读资格、绑定失效、未映射及写入缺口均可查看；连接器帮助说明筛选、输入输出、前置条件与重试语义。en、zh-Hans、fr、ja、ko 均已补充文案。响应通过 core 的 zod 与 `parseWithFallback` 解析；缺失或未知执行契约、未知连接器和写能力不能启用执行。

## 升级、迁移与恢复

绑定任务要求守护进程声明 `ontology-behaviors-v1`。旧守护进程被拒绝领取，需更新并重新注册。任务 06 中已经固定但没有新 execution 策略的旧领取不会自动升级授权，需重新派发；同一领取切换策略会失败。

迁移 674 创建 `ontology_behavior_operation`，无外键或级联。迁移 675 单独以一条 `CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS` 建立操作身份索引；对应 down migration 也单独并发删除索引。已登记迁移 runner 的 INVALID 索引清理钩子，新增表同时纳入工作区删除流程、删除图与清单。sqlc 使用仓库固定的 v1.31.1 生成，674/675 已在当前受管开发数据库应用。

迁移被中断时使用既有 runner 重试，让登记的钩子检查和清理 INVALID 索引后重建；索引名称存在不代表有效。若成功迁移后的索引被外部破坏，维护时检查 `pg_index.indisvalid` 和重复身份，再按 675 的确切 DDL 恢复索引，保留结果及审计记录。不能用清空数据库或环境重建处理。运行和测试均使用工作区受管环境，没有复制其他环境文件或手建数据库。

## 验证记录

已在约定的业务 HTTP、MCP 和官方 Harness 假模型边界经历失败测试后实现。

- 真实数据库的行为 HTTP 用例经过候选审阅、G0、岗位保存和真实领取，创建并发布真实资产后由映射查询返回该资产；验证准确身份、结果保存、回查、修改参数冲突及并发重试。覆盖伪造作用域、人工 token、未绑定行为、未知连接器、伪造批准、旧领取和撤销绑定。
- 使用实际 Auth、中间件和业务 handlers，拒绝任务凭据访问原始资产 GET/POST、issue 更新和岗位管理，即使伪造身份及工作区 headers 也不能绕行。真实 router 集成用例及并发索引迁移检查通过。
- `go test -race ./internal/handler -run 'TestOntology(RoleBinding|Behavior)' -count=1` 通过；守护进程的 Harness/资产/身份检查 race 用例通过。旧守护进程缺少 capability 时的领取拒绝已覆盖。
- `TestHarnessDistributionRunsRestrictedOntologyBehavior` 使用固定官方分发、实际受管 backend 与 MCP，假模型只看到三个工具并完成一次映射查询；自定义凭据和额外 MCP 没有进入模型或获得工具可达性。模型和外部 HTTP 边界为显式夹具，未调用真实供应商。
- Core 定向 20 项、Views 岗位交互 9 项通过；完整 `pnpm typecheck --concurrency=1` 12 个任务、`pnpm lint --concurrency=1` 9 个任务通过。最终局部调整后的 Views 类型检查及三个界面文件定向 lint 通过。
- 完整前端以六个工作区、顺序工作区执行及每个工作区最多两个 worker 运行：Core 180 文件 / 2339 项、Views 485 / 6045、Desktop 60 / 668、Web 35 / 279、Docs 3 / 16、UI Lab 8 / 46 全部通过，共 771 文件 / 9393 项。
- 浏览器使用真实共享组件及 API client、显式 HTTP 夹具：en/zh-Hans × 1280px/390px 配置映射、预览并保存；四组无脚本错误或横向溢出，已检查最终中文窄屏截图。这是组件级浏览器验收，未声称完整应用或 Electron 验收。
- Harness 3 项 Node 测试、Nuwa 18 项 Python 测试通过；完整 Go agent race 套件通过。`make build` 通过，打包官方 Harness 并构建 server、完整 multica CLI 及 migrate。

### 完整检查的限制

已执行受管环境下完整 Go regular race 套件。首轮使用宿主 Git 2.25.1，daemon、execenv、repocache 的 Git 能力测试失败；使用已有 Git 2.50.1 对这三个完整包 race 复跑均通过，无需修改产品代码。handler 中仅工作区删除清单检查失败：开发库既有 13 张不属于本分支的历史表未分类，`missing=[]`，本次新表已归类。因此不把首次完整后端运行报告为全绿。

未分类历史表为 `model_execution`、`model_execution_event`、`training_access_denial`、`training_artifact`、`training_dataset`、`training_dataset_object`、`training_dataset_version`、`training_handoff`、`training_model_version`、`training_plan`、`training_plan_stage`、`training_project_policy_event`、`training_worker`。与任务 06 已记录的环境漂移一致，未清理这些表或扩大工作区删除权限。

当前宿主 Node 22.23.1 的版本提示保留，官方假模型运行使用分发自带 Node。未改动或验证 mobile，未运行真实智能体 CLI、真实模型账户、GPU 训练或生产写入，也没有部署。`git diff --check` 通过。

## 主智能体审查

按照单智能体要求，自行完成 code-review 的两条审查轴，检查基线 `808d0b83c` 之后的本次修改及新增文件。

- **Standards**：检查包依赖方向、Query 服务器状态、响应解析、可信 UUID 与工作区归属、事务锁顺序、并发索引及恢复、工作区清理、凭据环境及五种语言控件。没有未解决的本次规范问题。
- **Spec**：沿配置映射→固定领取→受限 Harness→MCP→真实业务服务→持久回查核对授权与阻断；核对定义不授予权限、旧 daemon 拒绝、撤销生效及绕行限制。写入连接器仍是明确的后续业务工单义务，当前保持受阻；没有把意图记录、提示词或查询前置检查描述为写授权或并发保护。完整检查限制如上。
