# 统一资产管理 M1 实施与验收记录

日期：2026-11-30。工作分支：`codex/unified-assets`；实施前源码基线：`60efad0a5`。本记录描述工作分支和开发环境的实际交付，不代表已经合并、发布客户端或部署生产。

## 交付范围

M1 在 Multica 内新增工作区共享的数据集与模型目录。草稿也向工作区成员可见；项目是关联和筛选条件。文件保留原处，目录记录不授予源文件权限，不自动复制、遍历、读取或计算源文件哈希。没有接入其他训练平台。

| 能力 | 实现 |
| --- | --- |
| 资产域 | `asset`、`asset_version`、`asset_file`、`asset_location`、`asset_relation`、`asset_audit` 六张表；迁移 605–618；无外键/级联，每个并发索引独立迁移 |
| 登记与治理 | 成员登记资产、创建和编辑草稿版本；owner/admin 发布与归档；写入和审计同事务提交；重复发布不重复审计 |
| 版本固定 | 发布固定登记声明；发布后不允许覆盖标签、元数据、清单或来源关系；修正须新建版本；revision 冲突返回 409 |
| 状态分离 | 发布、内容核验、人工审核、位置可用性分别表达；没有平台核验时 manifest digest、核验和位置检查时间保持未知 |
| 来源 | 登记任务、预标注工作流、项目资源或外部节点位置；关联必须在同一工作区；源记录被删除后独立返回 `source_reference_exists=false`，不伪造文件不可用检查结果 |
| 版本关系 | 只引用同工作区已发布来源版本，返回精确来源版本链接；不把派生声明当真实训练运行证据 |
| 页面 | 共享 Web/Desktop 资产列表、详情、登记表单、版本历史、声明文件分页、来源关系、发布/归档确认；工作区侧栏、命令搜索和桌面页签接线 |
| 筛选 | 名称/说明、类型、发布/核验/审核状态、格式、框架、任务类型、项目、标签；URL 保存条件；稳定排序、游标分页；同组版本条件必须命中同一版本 |
| 列表内容 | 精确匹配版本、类型、独立状态、格式/框架、数据集样本数、关联项目、标签和更新时间；指标及评测口径在版本详情查看 |
| 客户端契约 | 响应经过 zod 与 `parseWithFallback`；未知枚举安全降级；文件清单解析失败阻止编辑保存，避免空清单覆盖；Query key 含工作区 ID |
| 更新同步 | `asset:changed` 使当前工作区资产缓存失效；断线重连/工作区连接切换补刷；不把服务端资产数据存入 Zustand |
| 国际化 | 英语、简体中文、日语、韩语、法语资源及类型接线；移动端未纳入本期 |

实现入口：[服务](../../server/internal/service/asset.go)、[HTTP 边界](../../server/internal/handler/asset.go)、[SQL](../../server/pkg/db/queries/asset.sql)、[共享页面](../../packages/views/assets/assets-page.tsx)、[版本详情](../../packages/views/assets/asset-detail.tsx)。

## 页面与智能体协议

页面入口为 `/{workspaceSlug}/assets`，版本详情为 `/{workspaceSlug}/assets/{assetId}?version={versionId}`。默认列表只展示未归档资产的已发布匹配版本；显式选择草稿、全部或归档。全部表示未归档资产中的全部发布状态，归档单独选择。无版本参数的详情读取最新版本；页面和搜索工具均返回带精确版本的链接。

主要 API 均位于 `/api/workspaces/{id}/assets`：

| 请求 | 用途 |
| --- | --- |
| `GET /`、`POST /` | 共享目录筛选与登记 |
| `GET /{assetId}` | 最新版本声明 |
| `GET /{assetId}/versions`、`POST /{assetId}/versions` | 版本分页与新建草稿版本 |
| `GET /{assetId}/versions/{versionId}`、`PUT /{assetId}/versions/{versionId}` | 精确版本读取与草稿修改 |
| `POST /{assetId}/versions/{versionId}/publish` | owner/admin 按 revision 发布 |
| `POST /{assetId}/archive` | owner/admin 归档，保留来源文件 |
| `GET /{assetId}/versions/{versionId}/files` | 声明文件清单分页 |
| `GET /{assetId}/lineage` | 按资产分页读取直接来源版本关系 |

API 每次复核成员资格和工作区，机器凭据/智能体写入直接拒绝。普通 Native 运行新增四个只读 MCP 工具：`multica_search_assets`、`multica_get_asset`、`multica_list_asset_versions`、`multica_get_asset_lineage`。工具绑定任务凭据与 Task.WorkspaceID，不能由模型覆盖工作区、请求方法或路径；通用业务工具未放开资产路径。预标注裁片运行仍只有结果提交工具。

工具与页面使用同一套 API 筛选，返回匹配版本、独立状态、applied filters、分页游标和页面链接，明确 `files_managed=false`；不读取权重或源文件。MCP 业务 JSON 请求/响应边界为 1 MiB。登记/修改请求上限 768 KiB，每版本最多 1000 项文件声明、20 处来源和 20 项来源关系；分页默认 20、最多 100。清单编辑先加载所有已登记分页，加载或解析失败时禁止保存。

## 开发环境与迁移

- 迁移在当前 checkout 的受管开发数据库与独立创建的隔离验收数据库执行；隔离库从仓库迁移构建，用于避免旧开发库遗留表影响完整性检查。
- sqlc 已重新生成并纳入本工作区改动。此机 `make sqlc` 的模块网络解析失败后，使用已缓存的官方 sqlc v1.31.1 源码与同一 `server/sqlc.yaml` 完成生成，未改查询契约或生成器版本。
- 索引迁移注册了中断重试清理映射；完整迁移契约测试同时发现原有预标注 596–603 缺少相同注册，已一并补齐映射。
- 工作区删除事务包含六张资产表；删除目录元数据不访问或删除外部来源文件。
- 现有附件存储配置保持原值；没有创建生产 bucket，没有迁移历史文件或连接 GPU 启动训练。

## 验证记录

| 检查 | 当前结果 |
| --- | --- |
| 根目录 `pnpm typecheck` | 通过，11 个任务成功，包含 Web/Desktop |
| 根目录 `pnpm lint` | 通过；仓库现存 warning 保留，无 error |
| 全量 Go race | `bash scripts/test-go.sh --race` 通过，包含受 CLI 防护的 agent 包；随后对最后的路径校验和标签去重改动补跑 handler/service/daemon 资产专项 race，通过 |
| 前端全量 | 包级串行执行，core 173 文件/2272 项、desktop 60 文件/668 项、web 35 文件/279 项均通过，其他非 views 包也通过；views 首轮 472 文件通过、5 文件失败，失败项见下方说明，不能表述为整库单次全绿 |
| 失败组定向复验 | 仅复跑 views 的 5 个失败文件，`--maxWorkers=1`，5 文件/267 项全部通过；未重复运行已通过的整库阶段 |
| 浏览器 | Chromium 资产闭环通过，最终 1 项/51.8s；包含 390px 列表与详情无横向溢出断言、截图检查及页面无异常断言 |
| 完整 CLI 构建 | `make build` 通过，产出 server/multica/migrate 及 Harness 分发；manifest 与打包 Node 实测均为 24.9.0，Harness 为 0.2.2-alpha.2 |
| 迁移/删除契约 | 干净验收库完整迁移与工作区删除清单检查通过 |
| 静态检查 | `git diff --check` 通过；5 份方案/决策/交付文档的相对链接目标全部存在 |

使用合成账号/工作区/来源声明进行验收，E2E 通过 `TestApiClient` 创建和清理；未执行真实用户智能体 CLI、真实训练或生产文件读写。浏览器使用 `PLAYWRIGHT_BASE_URL=http://localhost:13698`，避免当前开发配置的远端 origin 热加载限制。测试截图和 trace 在本地 `test-results/`，不作为版本控制中的生产数据保存。

前端完整命令为 `pnpm exec turbo test --concurrency=1 --continue=always --filter='!@multica/mobile' -- --maxWorkers=4`，最终退出非零；views 中搜索、任务详情、计费、cron grammar 和 schedule editor 出现测试/清理 hook 超时及后续交互断言失败。对这 5 文件单进程定向复验全部通过，未修改无关产品实现或放宽断言。此前 Electron 本地依赖未完整安装的问题已用缓存中的同版本安装包补齐，桌面全套随后通过。浏览器曾在开发热更新堆栈捕获一次 Router 初始化异常；停止产品源码改动后复验通过，未过滤该异常。

本机宿主 Node 为 22.23.1，检查/打包时仍有 engine warning；完整构建按仓库打包脚本单独携带并验证了 Node 24.9.0。未运行移动端检查、真实智能体烟测、生产部署或大规模性能/备份恢复演练。

## 后续阶段与上线边界

M1 可提供统一目录、治理及查询，文件可用性和训练资格仍需独立证据。M2 私有存储、分片/续传、受控导入、服务端哈希、鉴权下载及 DB/对象联合备份恢复均未实现；M3 持久训练身份、执行/恢复、输入固定和模型自动登记均未实现。生产存储容量、备份及 GPU 目录映射尚未核验。

上线前需按环境发布迁移/API、Web/Desktop 与新 daemon/CLI，使用合成工作区复核访问隔离和精确版本链接；daemon 更新须检查活动运行并遵循现有运行时交接规范。回退应部署上一版入口/工具并保留资产表和审计，不能在有目录数据时执行 605 的破坏性 down 迁移。

总体目标仍按 [M1 → M2 → M3 实施计划](unified-asset-management-implementation-plan.zh.md) 跟踪；本记录只覆盖 M1。
