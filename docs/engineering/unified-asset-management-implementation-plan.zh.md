# Multica 数据与模型统一资产管理实施计划

日期：2026-11-18。状态：根据 Multica 当前代码复核后的方案；尚未实现、迁移或部署。入口位于 Multica 工作区，与任务、项目、智能体并列。本计划不依赖其他训练平台。

## 0. 当前状态与决策

检查依据为 Multica 源码、数据库迁移、部署配置和工程文档；本轮未查询生产数据库、登录生产主机核验 bucket、训练节点目录或备份，也未执行训练。

| 检查结果 | 证据与影响 |
| --- | --- |
| 没有统一训练资产域 | 有 workspace_model 推理配置、project_resource 外部资源引用、attachment 附件；没有 dataset/model asset version 和 manifest 目录 |
| 通用附件不适合大资产 | HTTP 文件上传限制 100 MiB，内置 artifact upload 限制 20 MiB；不能提高通用限制来替代资产传输协议 |
| 文件存储已有抽象 | server storage 支持 local 与 S3；启动时使用全局 storage，资产应注入独立存储实例/namespace，避免影响附件 |
| 本地目录仅是引用 | project_resource 的 local_directory 记录 daemon 与 local_path；API 服务不一定能访问该路径，且没有固定内容哈希 |
| 作业执行已有基础 | 官方 Harness 仅管理运行内作业；持久训练服务、资产版本锁定、产物归档及执行侧资产凭证尚需实现 |
| 页面可共享 | 已有工作区侧栏、路径、共享 views 和 Desktop 路由 |
| 生产资源状态未验证 | 未核验线上 bucket、对象/数据库备份、生产数据和 GPU 节点权限；目标存储设计不代表现状 |

**目标决策：** Multica 负责资产身份、版本、权限、检索、审计和训练关系；私有对象存储负责数据集/模型文件；训练节点只持有有期限的执行缓存。任务附件、项目目录引用和推理模型配置保持原用途。首期不采用其他系统连接器方案。

## 1. 范围与完成条件

首期包含 workspace-scoped 数据集与模型目录、固定版本与文件清单、Web/Desktop 页面、结构化筛选、智能体只读查询、专用私有资产存储，以及对附件/受控目录的 dry-run 导入。与现有持久作业关联输入输出元数据；训练仍由现有执行能力运行。

首期不自动改造 CVAT 状态机，不承诺仅靠目录阻止通用 Shell 训练；强制门禁、自动 CVAT webhook、移动端和生产模型部署管理单独排期。

验收定义：授权成员能在 Web/Desktop 找到固定数据/模型版本；页面和智能体结果一致；文件使用相同 workspace ACL 下载；中断上传可恢复；文件 hash 与 manifest 一致；跨 workspace 和未授权执行身份无法读取。

## 2. 数据模型

- asset：id、workspace_id、kind、name、description、project_id、tags、owner、default_version_id、archived_at。
- asset_version：asset_id、version label、typed metadata、manifest_digest、quality/publication/availability status、source evidence、created_by、created_at。
- asset_file：version_id、relative_path、role、size_bytes、sha256、content_type、storage_key、state。
- training_run：workspace_id、persistent_job_id、dataset version IDs、base model version ID、code/config/environment digest、state、output model version ID。
- asset_evaluation：model_version_id、dataset_version_id、split digest、protocol/code/environment、schema-validated metrics、report file ID。
- asset_relation：source version、target version、relation kind；训练输入输出以 training_run 为准。
- asset_audit：actor/agent/run/request、workspace、action、asset/version、outcome 和时间；不记凭据或文件内容。

新表使用单数名，不设 foreign key 或 cascade；服务层校验 workspace 与父子关系。索引使用独立并发迁移；运行 make sqlc。版本发布后文件清单及内容元数据不可覆盖；改标注、类别、split 或权重即新版本。manifest digest 覆盖规范化路径、文件 SHA-256/size、类别映射、split 和相关配置，不含绝对主机路径与时间戳。

数据版本记录 task type、类别、样本数、格式、split、审核凭证和校验报告。模型版本记录架构/框架、权重格式、基础模型、训练输入、配置/代码/环境摘要和产物清单。未知值明确保留，不从目录名猜测。

## 3. 文件存储与传输

### 3.1 存储职责

- 权威元数据：Multica PostgreSQL。
- 权威二进制：专用私有 multica-assets bucket 或等效隔离 namespace。
- 暂存：私有 staging key，按 upload session 隔离；校验后提升为不可覆盖的版本 key。
- 执行节点：按 workspace/job/version 派生的临时缓存，可清理、可重建。
- 开发环境：独立 local storage root；生产多 API 实例不能依赖容器本地盘。

当前 server/storage 的 S3/local 实现服务于通用附件。资产服务需注入独立 storage 实例，不切换全局配置、不复用附件公开 URL。P0 核验部署 S3 endpoint、bucket policy、容量、带宽、生命周期、备份和恢复；不满足隔离或恢复要求时先解决部署条件，不默认用容器磁盘作为生产权威存储。

### 3.2 上传协议

新增资产 upload session，创建时确定 workspace、asset/version 草稿、文件路径/大小/hash 和配额。part 上传可幂等重试；服务端限制总字节、文件数、并发、单 part 大小及 session TTL。finish 后核验 part 清单、实际长度与 hash，生成 manifest 并封存。失败 staging 按保留期回收。

优先使用对象存储 multipart；应用代理必须流式传输，禁止将整个数据包读入内存。浏览器只取得短时、限定对象/part 的授权，不能获得 bucket 凭据。下载每次检查 workspace、资产可见性和文件状态，可走鉴权流式代理或短时签名 URL。

训练输出由受限作业身份写入指定 run staging scope。服务端只接受该 run 的输出范围，校验后登记候选模型版本，不接受模型任意 storage key。

### 3.3 导入来源

- 附件：复制用户有权访问的 Multica attachment 到资产存储并重新计算 hash；不把 attachment URL 当长期 key。
- 本地目录：仅通过管理员配置的 daemon、允许根目录和受限导入任务读取；API 不直接访问另一主机路径。
- GPU 节点输出：通过受限作业/环境传输接口推送清单与文件；检查执行身份、workspace、job/run 绑定。
- 外部目录引用：可登记为未托管位置，注明 daemon、path 和 last verified；不承诺长期可用。

导入先 dry-run，报告文件数/总量/hash、元数据差异、审核凭证和冲突。确认后按来源身份 + manifest digest 幂等登记；源内容变化创建新版本。

## 4. API 与服务边界

页面与 Native 工具共用独立资产 service、过滤和授权逻辑：

| Endpoint | 行为 |
| --- | --- |
| GET /api/workspaces/{wsId}/assets | 类型、名称、状态、项目、标签等过滤；cursor 分页 |
| POST /api/workspaces/{wsId}/assets | 创建逻辑资产，要求写权限 |
| GET /api/workspaces/{wsId}/assets/{assetId} | 资产概要 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions | 版本列表 |
| POST /api/workspaces/{wsId}/assets/{assetId}/versions | 建草稿版本并提交受控来源 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId} | 固定版本详情与 manifest digest |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/files | 有界文件清单分页 |
| POST /api/workspaces/{wsId}/uploads | 创建上传 session |
| PUT /api/workspaces/{wsId}/uploads/{uploadId}/parts/{partNumber} | 上传或重传 part |
| POST /api/workspaces/{wsId}/uploads/{uploadId}/complete | 校验并封存 |
| GET /api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/files/{fileId}/content | 授权流式读或短时签名下载 |
| GET /api/workspaces/{wsId}/assets/{assetId}/lineage | 有界关系查询，按节点权限过滤 |

路径是接口草案；实现时沿用 workspace loader、统一错误和 UUID 规则。列表默认 20、最大 100，排序字段白名单，cursor 稳定；所有过滤在同一 version 上求值。总数、筛选 facets、lineage 均执行权限过滤。响应返回 applied_filters、matched_version_id、next_cursor 和 verified timestamp。不可见对象与不存在使用一致响应，避免 ID 枚举。

## 5. 页面与智能体

页面复用 packages/views，工作区 sidebar/path/tab metadata 同步，Web/Desktop 接线。列表与详情使用 TanStack Query，query key 必含 wsId；URL 持有筛选和排序，Zustand 只存耐久列偏好，不存服务端资产列表。覆盖空态、存储错误、上传失败、续传、权限拒绝和超大文件状态。

Native 增加只读工具：multica_search_assets、multica_get_asset、multica_list_asset_versions、multica_get_asset_lineage。接入 Definitions/Execute/IsReadOnly/capabilities/tool budget。workspace 与 actor 从当前运行解析，不接受模型传入的越权 workspace。默认返回摘要和页面链接；文件清单分页，不返回任意对象 URL。

## 6. 权限与生命周期

- 查询：workspace member + asset visibility；首期若只支持 workspace shared，就拒绝需私人 ACL 的导入。
- 创建/上传草稿：显式 asset write capability；管理员管理来源根目录和 workspace storage policy。
- 发布/标记可训练：由有发布权限的用户或受控流程完成，服务端验证审核凭证。
- Native agent：发起用户权限、agent/run permission 和 workspace binding 的交集；读写能力分离。
- 签名、daemon transfer credential 和 job token 不进入浏览器持久状态、模型上下文或日志。
- archive 不等于删文件；物理回收检查版本、训练/评测引用、workspace 所有权和保留期。
- 撤权后停止新上传/下载/执行授权；staging/session 按 TTL 清理并审计。

工作区删除时先阻止新操作、撤销授权并记录清理意图。仍被引用或共享的文件不得按前缀删除。对象删除、数据库状态和重试账本需明确顺序，不假设跨 DB/S3 原子事务。

## 7. 训练与 CVAT 关联

首期建立手工/受控关联，不把业务审核流程迁入资产页面：

1. 审核结束后，由有权限的用户/任务将固定数据输出导入 draft。
2. 校验来源、类别映射、标注文件、split、SHA-256 与审核收据。
3. 发布为可训练版本，固定 dataset version 和 manifest digest。
4. 训练提交绑定数据版本、基础模型版本、代码/config/environment 和幂等 run key。
5. 执行节点启动前物化输入并复核 manifest；不一致则拒绝启动。
6. 作业完成后上传 run scope；核验权重/配置/报告并登记候选模型版本。
7. 评测固定测试数据版本、split、协议、代码和设备口径；口径不同不做排名。

通用 shell/持久作业入口可绕过目录。若要求强制门禁，独立实现受管提交器，限制业务身份通用写命令并在 daemon/job host 验证凭证。需回归现有作业生命周期、排队、查询、取消和重启语义。

## 8. 分阶段工作计划

估算按单名熟悉仓库的工程师，含实现与回归，不含等待权限、硬件和业务审核：

| 阶段 | 任务 | 退出条件 | 估算 |
| --- | --- | --- | --- |
| P0 存储与数据盘点 | 确认 S3/local 部署、容量/备份；盘点数据/模型来源与权限 | 可用存储与数据清单 | 2–4 天 |
| P1 资产域/API | migrations/sqlc、service/handlers、workspace ACL、版本/manifest、审计、分页 | DB 测试通过，跨 workspace 拒绝 | 5–8 天 |
| P2 文件通路 | 独立 storage、multipart session、校验封存、鉴权下载、清理重试 | 大文件续传和 hash 对账通过 | 5–8 天 |
| P3 Web/Desktop | 导航、共享列表/详情/筛选、上传状态、多语言 | URL 与权限态通过 | 5–8 天 |
| P4 Native 查询工具 | schema、执行、只读分类、能力发现/预算、运行身份 | 与页面结果一致 | 2–4 天 |
| P5 导入/作业关联 | 附件及受控目录导入、run 输入/输出绑定、候选模型登记 | 幂等和端到端关联通过 | 5–9 天 |
| P6 上线与恢复 | 压测、备份恢复、失败注入、部署/回退、监控 | 候选环境演练通过 | 3–5 天 |
| P7 强制训练门禁（可选） | 收敛通用执行权限、受管提交、节点核验 | 现有作业场景全部回归 | 1–3 周以上 |

P0–P6 约 27–46 个工作日。P0–P4 可先交付目录、上传、页面和智能体查询；P5 完成训练关联闭环。存储准备、历史整理和 P7 不计入首期页面工期。

## 9. 代码改动边界

- server/internal/service、server/internal/handler、server/cmd/server/router.go：资产域、workspace handlers、上传 session 与 ACL。
- server/pkg/db/queries、server/migrations：asset/version/file/run/evaluation/audit 元数据。
- server/internal/storage：独立 storage 配置；不改变附件 storage 语义。
- packages/core/assets、packages/core/api、packages/core/types：schema、query keys、API client、fallback parsing。
- packages/views/assets、sidebar/path/tab metadata/locales：共享页面和导航。
- apps/web workspace assets route、Desktop routes：平台接线。
- server/internal/daemon：首期只读工具；后续受控作业传输。
- deploy/harness：P0 后才加专用 bucket policy/credentials 或 private volume。

不在 packages/ui 放业务逻辑，不在 packages/views 定义 store。workspace query keys 含 wsId。UI 使用的 API 数据经 zod 与 parseWithFallback。

## 10. 测试与验收

- API/DB：跨 workspace、错误父子关系、同版本筛选、cursor 稳定性、未知 enum、撤权拒绝和审计。
- 上传：超限、缺片、重复 part、内容不同的重传、hash mismatch、finish 超时、并发 finalize、worker restart、staging TTL。
- 存储：key traversal、签名 scope/TTL、Range、内容类型、断流、S3/local 隔离；回归旧附件 URL。
- 导入：路径越界、软链接逃逸、目录变化、重复 dry-run/commit、附件权限、内容变化新版本。
- 页面：Web/Desktop 路由、URL 筛选、键盘、错误及续传状态，使用 TestApiClient。
- Agent：schema、workspace binding、只读分类、预算裁剪和分页；不调用真实 agent CLI。
- 作业关联：伪执行器验证固定输入、输出 scope 和重复完成事件；真实训练只在明确授权的隔离环境验收。

按改动运行 Go tests、pnpm typecheck/lint/test 和必要 E2E；DB 测试使用仓库托管环境。文档阶段只做链接检查和 git diff --check。

## 11. 备份、部署和回退

资产数据库和对象必须可联合恢复。P0 记录目标 RPO/RTO；恢复时抽样下载固定版本并核对 manifest/hash。对象保留策略不得早于数据库备份保留期。执行缓存不是备份。

上线顺序：确认 bucket/volume、私有策略和备份；部署向后兼容 schema；部署 API 与 storage；候选 workspace 用合成数据验证上传/恢复/筛选；部署 Web/Desktop/daemon 工具；小范围启用并观察错误与容量。daemon/job service 更新前先检查活动作业。

回退先关闭新入口和上传 session，保留已登记数据与审计，不立即删对象或回滚破坏性 migration。确认无活动 run 引用后处理 staging 和孤立对象。保持附件 storage 配置不变，确保旧附件仍可读。

## 12. 依据与限制

- [仓库规则](../../AGENTS.md)、[中文约定](../../apps/docs/content/docs/developers/conventions.zh.mdx)。
- [工作区模型设置](workspace-models.zh.md)、[CVAT 审核流程](cvat-agent-workflow.zh.md)、[当前内置执行边界](deepseek-harness-runtime.zh.md)。
- [storage 接口](../../server/internal/storage/storage.go)、[本地实现](../../server/internal/storage/local.go)、[S3 实现](../../server/internal/storage/s3.go)、[附件 handler](../../server/internal/handler/file.go)。
- [项目资源 handler](../../server/internal/handler/project_resource.go)、[项目资源查询](../../server/pkg/db/queries/project_resource.sql)、[workspace_model 表](../../server/migrations/589_workspace_models.up.sql)。
- [内置附件与产物工具](../../server/internal/daemon/harness_platform_files.go)、[官方 Harness 适配](../../server/pkg/agent/harness.go)。

本计划描述目标设计，不代表生产对象存储、GPU 路径、容量、备份或历史审核数据已经验证。
