# Multica 数据与模型统一资产管理实施计划

初稿：2026-11-18；源码复核基线：2026-11-30（`60efad0a5`）。实施状态：M1 已在 `codex/unified-assets` 工作分支实现并完成开发环境验收，迁移已在开发与隔离验收数据库执行，未部署生产；实际交付与完整检查结果见[M1 实施记录](unified-asset-management-m1-acceptance.zh.md)。目录在工作区共享，允许待核验登记及管理员发布，发布不改变核验状态。入口位于 Multica 工作区，与任务、项目、智能体并列。本计划不依赖其他训练平台。

最新事实与确认后的决策见[当前项目复核](unified-asset-management-review-20261130.zh.md)。已确认 M1 目录与查询、M2 文件托管、M3 训练自动关联的顺序；M2 已完成开发环境回归，见[M2 实施记录](unified-asset-management-m2-progress.zh.md)；M3 已实现持久运行与共享页面，验收进度见[M3 实施记录](unified-asset-management-m3-progress.zh.md)。部署和真实训练验证另行开展。

## 0. 实施前状态与已确认决策

下表保留 `60efad0a5` 的检查基线。依据为 Multica 源码、数据库迁移、部署配置和工程文档；未查询生产数据库、登录生产主机核验 bucket、训练节点目录或备份，也未执行训练。

| 检查结果 | 证据与影响 |
| --- | --- |
| 没有统一训练资产域 | 有 workspace_model 推理配置、project_resource 外部资源引用、attachment 附件；没有 dataset/model asset version 和 manifest 目录 |
| 通用附件不适合大资产 | HTTP 文件上传限制 100 MiB，内置 artifact upload 限制 20 MiB；不能提高通用限制来替代资产传输协议 |
| 文件存储已有抽象 | server storage 支持 local 与 S3；启动时使用全局 storage，资产应注入独立存储实例/namespace，避免影响附件 |
| 本地目录仅是引用 | project_resource 的 local_directory 记录 daemon 与 local_path；API 服务不一定能访问该路径，且没有固定内容哈希 |
| 作业执行已有基础 | 官方 Harness 仅管理运行内作业；持久训练服务、资产版本锁定、产物归档及执行侧资产凭证尚需实现 |
| 预标注来源证据已有实现 | preannotation_workflow/item/unit 持久化来源哈希、裁片结果、CVAT baseline 与 import_receipt；状态止于 ready_for_human_review，不能等同人工审核通过 |
| 页面可共享 | 已有工作区侧栏、路径、共享 views 和 Desktop 路由 |
| 生产资源状态未验证 | 未核验线上 bucket、对象/数据库备份、生产数据和 GPU 节点权限；目标存储设计不代表现状 |

**目标职责：** Multica 负责资产身份、版本、权限、检索、审计和训练关系；M1 登记现有位置，M2 推荐由私有对象存储保存托管文件，后续训练节点使用执行缓存。已经实现独立私有字节存储，以及默认关闭的持久训练执行器协议；这些开发结果不代表生产部署已经核验。任务附件、项目目录引用和推理模型配置保持原用途。首期不采用其他系统连接器方案。

## 1. 范围与完成条件

用户已确认 M1 首期包含 workspace-scoped 数据集与模型目录、版本/来源详情、Web/Desktop 页面、结构化筛选及普通 Native 智能体只读查询。资产记录在工作区成员间共享，包括草稿；项目只用于归属与筛选。来源凭据与原文件权限不随目录共享自动开放。

M1 完成条件：页面与智能体结果一致；跨工作区和未授权身份拒绝访问；来源声明与平台核验明确区分；位置变化不静默覆盖固定版本。已确认允许待核验登记；普通成员登记/编辑草稿，owner/admin 发布/归档，智能体只读。owner/admin 可发布待核验记录，发布后仍显示待核验，不赋予已审核、已托管或可训练结论，详见复核文档第 5 节。

M2 紧随提供专用私有存储、分片上传/续传、受控附件/目录导入及下载；M1 不依赖这些能力上线。M3 独立设计持久训练和自动输出登记。CVAT 自动审核事件、强制训练门禁、移动端和模型部署另列后续范围。

## 2. 数据模型

- asset：id、workspace_id、kind、name、description、project_id、tags、owner_id、archived_at、created_at、updated_at。M1 不存 default_version_id；列表在满足同一组版本条件的版本中选最新匹配版本，返回其精确 ID；默认只匹配已发布版本。
- asset_version：asset_id、version label、revision、typed metadata、source_summary、可为空的 manifest_digest/verified_at、publication/verification/review status、created_by、created_at、published_at。revision 用于草稿修改及发布冲突检测；位置可用性单独保存在 asset_location。
- asset_file：version_id、relative_path、role、size_bytes、sha256、content_type、verification state；未知字段允许缺失，不伪造 digest。M2 增加托管对象关联。
- asset_location：workspace_id、asset/version、来源类型、受控位置标识、核验时间、可用性与证据；登记不意味着服务器可读取源文件。
- asset_training_run（M3）：workspace_id、persistent_job_id、dataset version IDs、base model version ID、code/config/environment digest、state、output model version ID。
- asset_evaluation（M3）：model_version_id、dataset_version_id、固定测试版本 manifest 与 split、protocol/code/environment/device、schema-validated metrics 和 executor_reported 来源；报告文件可随模型文件清单托管。M1 只记录带评测口径的指标声明。
- asset_relation：source version、target version、relation kind；M1 来源必须为同工作区已发布版本，不能引用仍可修改的草稿；真实训练输入输出待 M3 由 training_run 记录。
- asset_audit：M1 记录 workspace、asset/version、actor_id、action、revision 和时间，与登记/修改/发布/归档事务一起提交；不记凭据或文件内容。文件传输、下载以及持久训练身份审计分别在 M2/M3 扩展。

新表使用单数名，不设 foreign key 或 cascade；服务层校验 workspace 与父子关系。索引使用独立并发迁移；SQL 变更后重新生成 sqlc。发布固定版本登记声明，不代表平台已封存源文件。版本发布后文件清单及内容定义不可覆盖；改标注、类别、split 或权重即新版本。M1 未实现核验器，不生成 manifest digest；M2 的摘要协议须覆盖规范化路径、文件 SHA-256/size、类别映射、split 和相关配置，不含绝对主机路径与时间戳。

数据版本记录 task type、类别、样本数、格式、split、审核凭证和校验报告。模型版本记录架构/框架、权重格式、基础模型、训练输入、配置/代码/环境摘要和产物清单。未知值明确保留，不从目录名猜测。

### M1 登记和状态实施约定

M1 提供人工登记表单和来源关联，必填资产类型、名称、版本标签、责任人及来源说明；数据格式/样本数、框架/指标、文件清单和 hash 等允许未知。来源可关联当前工作区任务、预标注工作流、项目资源，或记录受控节点位置说明；不新增远端目录抓取、自动遍历、自动 hash worker 或文件上传通道。外部来源文字和统计均注明为登记声明，服务器没有核验时不填核验成功时间。

| 状态维度 | M1 语义 |
| --- | --- |
| 目录生命周期 | 草稿、已发布、已归档；owner/admin 发布及归档，草稿按已确认权限编辑 |
| 内容核验 | 待核验与有明确范围的核验结果分别记录；管理员发布不提升核验状态，已有局部收据不能代表整套数据核验完成 |
| 人工审核 | 缺证据显示未知/待审核；CVAT 预标注导入收据不能单独证明审核通过 |
| 位置可用性 | 未检查、最近检查结果及时间分别表达；没有可用性检查时保持未知，不能用上次保存时间冒充检查时间 |
| 文件托管 | M1 登记现有来源，保持未托管语义；M2 完成复制与校验后才记录受管文件 |

发布和草稿编辑采用版本修订条件检查，发生竞争时返回冲突并要求刷新，不允许静默覆盖。重复发布不生成重复版本；发布审计与数据库状态写入保持同一事务。已发布内容定义修正使用新版本；后续核验收据和位置状态作为独立证据记录，不能改写发布时的版本声明。


## 3. 文件存储与传输（M2）

### 3.1 存储职责

- 权威元数据：Multica PostgreSQL。
- 权威二进制：专用私有 multica-assets bucket 或等效隔离 namespace。
- 暂存：私有 staging key，按 upload session 隔离；校验后提升为不可覆盖的版本 key。
- 执行节点：按 workspace/job/version 派生的临时缓存，可清理、可重建。
- 开发环境：独立 local storage root；生产多 API 实例不能依赖容器本地盘。

当前 server/internal/storage 的 S3/local 实现服务于通用附件；S3 已有 UploadStream、GetReader 和签名下载，但没有资产 multipart session 协议，上传默认设置 public 缓存语义。可复用 SDK/流式读写经验，资产需单独实现私有缓存策略与传输接口。资产服务需注入独立 storage 实例，不切换全局配置、不复用附件公开 URL。M2 准备阶段核验部署 S3 endpoint、bucket policy、容量、带宽、生命周期、备份和恢复；不满足隔离或恢复要求时先解决部署条件，不默认用容器磁盘作为生产权威存储。

### 3.2 上传协议

新增资产 upload session，创建时确定 workspace、asset/version 草稿、文件路径/大小/hash 和配额。part 上传可幂等重试；服务端限制总字节、文件数、并发、单 part 大小及 session TTL。finish 后核验 part 清单、实际长度与 hash，生成 manifest 并封存。失败 staging 按保留期回收。

优先使用对象存储 multipart；应用代理必须流式传输，禁止将整个数据包读入内存。浏览器只取得短时、限定对象/part 的授权，不能获得 bucket 凭据。下载每次检查 workspace、资产可见性和文件状态，可走鉴权流式代理或短时签名 URL。

M3 由运维配置的可信执行器只写本运行输出目录，可信协调器核验清单后经 M2 上传账本登记候选模型草稿。执行器不接收人工登录、数据库或 bucket 凭据；未增加可复用的作业写 token，也不接受执行器任意 storage key。此路径不提供通用 Shell 的系统级强制门禁。

### 3.3 导入来源

- 附件：复制用户有权访问的 Multica attachment 到资产存储并重新计算 hash；不把 attachment URL 当长期 key。
- 本地目录：使用源节点同机的人工 CLI、运维私有根目录白名单及预览计划；API 不直接访问另一主机路径，也不提供浏览器远程扫描 daemon 磁盘。
- GPU 节点输出：由配置的持久执行器按 run ID 将结果物化到固定运行目录，再由协调器核验、归集；适配器须能在缓存丢失后重新取回相同终态产物。真实 GPU 适配另行部署验收。
- 外部目录引用：可登记为未托管位置，注明 daemon、path 和 last verified；不承诺长期可用。

导入先 dry-run，报告文件数/总量/hash、元数据差异、审核凭证和冲突。确认后按来源身份 + manifest digest 幂等登记；源内容变化创建新版本。

## 4. API 与服务边界（分期草案）

页面与 Native 工具共用独立资产 service、过滤和授权逻辑：

| Endpoint | 行为 |
| --- | --- |
| GET /api/workspaces/{wsId}/assets | 类型、名称、状态、项目、标签等过滤；cursor 分页 |
| POST /api/workspaces/{wsId}/assets | 创建逻辑资产，要求写权限 |
| GET /api/workspaces/{wsId}/assets/{assetId} | 资产概要 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions | 版本列表 |
| POST /api/workspaces/{wsId}/assets/{assetId}/versions | 建草稿版本并提交受控来源 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId} | 版本声明与独立状态、可为空的 manifest digest |
| PUT /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId} | 编辑草稿，校验版本修订条件 |
| POST /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/publish | owner/admin 发布，包括待核验记录；核验状态保持原值 |
| POST /api/workspaces/{wsId}/assets/{assetId}/archive | owner/admin 归档目录，不删除源文件 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/files | 有界文件清单分页 |
| POST /api/workspaces/{wsId}/uploads | 创建上传 session |
| PUT /api/workspaces/{wsId}/uploads/{uploadId}/parts/{partNumber} | 上传或重传 part |
| POST /api/workspaces/{wsId}/uploads/{uploadId}/complete | 校验并封存 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/files/{fileId}/content | 授权流式读或短时签名下载 |
| GET /api/workspaces/{wsId}/assets/{assetId}/lineage | 有界关系查询，按节点权限过滤 |

M1 实现目录登记、草稿编辑、发布/归档、版本、来源及有界关系查询相关端点；上传 session、part、complete 和文件 content 端点属于 M2。路径是接口草案；实现时沿用 workspace loader、统一错误和 UUID 规则。列表默认 20、最大 100，排序字段白名单，cursor 稳定；所有过滤在同一 version 上求值。总数、筛选 facets、lineage 均执行权限过滤。响应返回 applied_filters、matched_version_id、next_cursor 和可为空的 verified timestamp；更新时间与核验时间分开。页面和智能体使用相同默认条件（已发布且未归档），草稿/归档通过显式筛选查询；待核验的已发布记录可以返回，必须保留独立核验状态。不可见对象与不存在使用一致响应，避免 ID 枚举。

## 5. 页面与智能体

页面复用 packages/views，工作区 sidebar/path/tab metadata 同步，Web/Desktop 接线。列表与详情使用 TanStack Query，query key 必含 wsId；URL 持有筛选和排序，Zustand 只存耐久列偏好，不存服务端资产列表。M1 覆盖空态、来源待核验/失效、权限拒绝和查询失败；M2 增加存储错误、上传失败、续传和超大文件状态。

普通 Native 运行在 server/internal/daemon/harness_platform.go 的运行级 MCP host 中增加只读工具：multica_search_assets、multica_get_asset、multica_list_asset_versions、multica_get_asset_lineage。工具以服务端绑定的 mat_ 任务凭据和 X-Workspace-ID 调用资产 API，复用页面的过滤与授权；还需核对任务身份在新路由上的访问规则。现有 multica_request 路径白名单不包含资产接口，不能仅增加提示词便认为已接通。

不再接入旧 Definitions/Execute/IsReadOnly 或旧工具预算机制；当前官方 Harness 配置只支持 write_files 和 shell。资产读写授权在业务服务端实现，不假定已有 asset capability。托管预标注裁片运行只保留结构化结果提交工具，不添加资产搜索。workspace 与 actor 从当前运行解析，不接受模型传入的越权 workspace。默认返回摘要和页面链接；文件清单分页，业务 JSON 请求/响应保持在现有 1 MiB 边界以内，不通过该工具传输大文件。

## 6. 权限与生命周期

- 查询：首期工作区成员共享目录，项目不是权限边界；不能把需私人 ACL 的来源直接公开登记。草稿亦共享，原文件权限和凭据独立处理。
- M1 登记/编辑草稿：普通成员、owner/admin 可操作；所有资产写 API 拒绝智能体身份，避免其通过通用业务请求或 CLI 绕过只读工具限制。M2 上传权限沿用此治理基础，管理员管理来源根目录和 workspace storage policy。
- 发布/归档：仅 owner/admin；归档不删除源文件。发布不等于内容核验、人工审核或可训练资格；待核验记录允许发布，但内容核验状态保持原值。后续标记可训练须另行验证对应来源和审核证据。
- Native agent：先核实任务凭据可表达的责任主体与发起人语义，再落实资产可见范围、成员权限和工作区绑定；不能假定现有任务 token 已实现任意发起用户的资产权限交集。资产工具读写授权与 shell/write_files 配置分别处理。
- 签名、daemon transfer credential 和 job token 不进入浏览器持久状态、模型上下文或日志。
- archive 不等于删文件；物理回收检查版本、训练/评测引用、workspace 所有权和保留期。
- 撤权后停止新上传/下载/执行授权；staging/session 按 TTL 清理并审计。

工作区删除时先阻止新操作、撤销授权并记录清理意图。仍被引用或共享的文件不得按前缀删除。对象删除、数据库状态和重试账本需明确顺序，不假设跨 DB/S3 原子事务。

## 7. 训练与 CVAT 关联

已有托管预标注工作流保存来源清单、裁片结果、CVAT 快照和导入收据，应引用这些来源证据，避免复制其调度状态机。其 ready_for_human_review 仅表示待人工审核；审核后必须重新导出固定标注并核验审核证据，不能把预标注基线直接登记成已审核训练版本。对外展示证据须采用字段白名单，不能直接暴露含推理凭据的 model_config 快照。

以下训练闭环已经形成 M3 应用代码和测试专用执行器验证路径；生产适配器、GPU 和部署验收不包含在开发验证结论内：

1. 审核结束后，由有权限的用户/任务将固定数据输出导入 draft。
2. 校验来源、类别映射、标注文件、split、SHA-256 与审核收据。
3. 发布固定版本，并由 owner/admin 对 dataset version 和 manifest digest 另行授权训练；保持人工审核状态独立。
4. 训练提交绑定数据版本、基础模型版本、代码/config/environment 和幂等 run key。
5. 执行节点启动前物化输入并复核 manifest；不一致则拒绝启动。
6. 作业完成后上传 run scope；核验权重/配置/报告并登记候选模型版本。
7. 评测固定测试数据版本、split、协议、代码和设备口径；口径不同不做排名。

受管提交已经使用独立持久运行、租约 fencing 和执行器幂等协议。通用 shell 仍可能绕过目录，系统级强制门禁继续另列范围；不能把可信执行器进程误称为系统沙箱。

## 8. 已确认分期与实施步骤

| 阶段 | 工作 | 退出条件 |
| --- | --- | --- |
| M1.0 规则定稿（已完成） | 待核验登记、共享范围、成员治理及待核验发布规则已确认 | 发布、内容核验、审核与可用性分开表达 |
| M1.1 资产域/API | asset/version/file/location、来源证据、审计、共享授权、分页/同版本筛选 | DB/API 权限及筛选检查通过 |
| M1.2 Web/Desktop | 工作区导航、共享列表/详情、登记入口、URL 筛选、多语言 | 两端路由、空态、待核验和失效状态一致 |
| M1.3 只读 MCP | 运行级 host、资产 API、任务身份绑定、摘要/分页 | 页面与智能体一致，裁片模式不暴露资产工具 |
| M1.4 目录验收 | 登记/变更/归档、跨工作区、来源失效、撤权、审计与回归 | 在候选工作区可验收，原文件不被迁移或删除 |
| M2 文件托管（开发验收通过，见 [实施记录](unified-asset-management-m2-progress.zh.md)） | 存储盘点、私有配置、multipart、校验、导入、鉴权下载、清理、恢复 | 大文件中断/撤权/恢复通过 |
| M3 训练自动关联（应用实现与伪执行器验证，见 [记录](unified-asset-management-m3-progress.zh.md)） | 持久训练身份与执行器、输入固定、恢复、输出登记、评测来源 | 执行与来源完整可追溯 |

M1 按单名熟悉仓库的工程师粗估 **13–20 个工作日**，按顺序投入计算，包含各步骤必要测试，不作并行压缩：

| 工作包 | 估算 |
| --- | --- |
| 领域 schema、迁移/sqlc、核心契约 | 2–3 天 |
| 登记/草稿/发布/归档 API、授权、筛选、审计与行为测试 | 4–6 天 |
| Web/Desktop 共享页面、表单、导航、多语言和状态接线 | 3–5 天 |
| 普通 Native MCP 查询、任务身份绑定和一致性测试 | 2–3 天 |
| 两端验收、错误/并发场景、部署及回退检查 | 2–3 天 |

估算前提：M1 手动登记与来源关联，使用已有 PostgreSQL/托管开发环境和官方运行时；没有文件迁移、自动目录扫描、新核验执行器、训练提交或真实训练验收；合成数据足以验收。历史整理、生产审批和资源等待另计。遇到新的源码问题或契约变更时更新估算。原 25–42/27–46 天总估算撤回，M2/M3 在各自范围及存储/执行条件明确后独立估算；强制训练门禁另列范围。

## 9. 代码改动边界

- server/internal/service、server/internal/handler、server/cmd/server/router.go：资产域、workspace handlers、上传 session 与 ACL。
- server/pkg/db/queries、server/migrations：asset/version/file/run/evaluation/audit 元数据。
- server/internal/assetstore：独立私有 local/S3 存储与分片读回核验；不改变 server/internal/storage 的附件语义。
- packages/core/assets、packages/core/api、packages/core/types：schema、query keys、API client、fallback parsing。
- packages/views/assets、sidebar/path/tab metadata/locales：共享页面和导航。
- apps/web workspace assets route、Desktop routes：平台接线。
- server/internal/daemon：首期只读工具；后续受控作业传输。
- deploy/harness：M2 存储核验后增加专用私有存储配置；M1 不修改附件 storage 或要求新建 bucket。

不在 packages/ui 放业务逻辑，不在 packages/views 定义 store。workspace query keys 含 wsId。UI 使用的 API 数据经 zod 与 parseWithFallback。

## 10. 测试与验收

- API/DB：跨 workspace、错误父子关系、同版本筛选、cursor 稳定性、未知 enum、撤权拒绝和审计；资料缺失可登记为待核验；普通成员发布/归档拒绝，owner/admin 允许；待核验记录发布后核验状态不变；并发编辑/发布不能静默覆盖；重复发布幂等；智能体对所有资产写端点均拒绝。
- 上传：超限、缺片、重复 part、内容不同的重传、hash mismatch、finish 超时、并发 finalize、worker restart、staging TTL。
- 存储：key traversal、签名 scope/TTL、Range、内容类型、断流、S3/local 隔离；回归旧附件 URL。
- 导入：路径越界、软链接逃逸、目录变化、重复 dry-run/commit、附件权限、内容变化新版本。
- 页面：Web/Desktop 路由、URL 筛选、键盘、待核验标记、共享草稿及角色操作，使用 TestApiClient；续传与下载在 M2 验收。
- Agent：MCP schema/host、任务凭据与 workspace binding、只读 API 授权、分页与响应大小限制、裁片模式不得发现资产工具；不调用真实 agent CLI。
- 作业关联：伪执行器验证固定输入、输出 scope 和重复完成事件；真实训练只在明确授权的隔离环境验收。

按改动运行 Go tests、pnpm typecheck/lint/test 和必要 E2E；DB 测试使用仓库托管环境。文档阶段只做链接检查和 git diff --check。

## 11. 备份、部署和回退

资产数据库和对象必须可联合恢复。M2 准备阶段记录目标 RPO/RTO；恢复时抽样下载固定版本并核对 manifest/hash。对象保留策略不得早于数据库备份保留期。执行缓存不是备份。

M1 上线顺序：部署向后兼容 schema 与 API；候选工作区使用合成数据登记、发布、查询和归档；部署 Web/Desktop 与普通 Native 只读工具，验证两端及智能体一致性，再小范围启用。M1 无资产 bucket 依赖，不迁移或删除源文件。M2 才在私有存储与备份核验后部署上传/导入/下载能力，并演练 DB/对象联合恢复。daemon 更新前先检查活动运行；未来独立训练服务需另定排空与恢复流程。

M1 回退关闭新入口及资产工具，保留目录数据和审计，不回滚破坏性 migration。M2 回退另行停止上传 session 与对象写入，在确认无活动引用后处理 staging 和孤立对象。保持附件 storage 配置不变，确保旧附件仍可读。

## 12. 依据与限制

- [仓库规则](../../AGENTS.md)、[中文约定](../../apps/docs/content/docs/developers/conventions.zh.mdx)。
- [工作区模型设置](workspace-models.zh.md)、[CVAT 审核流程](cvat-agent-workflow.zh.md)、[当前内置执行边界](deepseek-harness-runtime.zh.md)。
- [storage 接口](../../server/internal/storage/storage.go)、[本地实现](../../server/internal/storage/local.go)、[S3 实现](../../server/internal/storage/s3.go)、[附件 handler](../../server/internal/handler/file.go)。
- [项目资源 handler](../../server/internal/handler/project_resource.go)、[项目资源查询](../../server/pkg/db/queries/project_resource.sql)、[workspace_model 表](../../server/migrations/589_workspace_models.up.sql)。
- [内置附件与产物工具](../../server/internal/daemon/harness_platform_files.go)、[官方 Harness 适配](../../server/pkg/agent/harness.go)。

本计划描述目标设计，不代表生产对象存储、GPU 路径、容量、备份或历史审核数据已经验证。
