# Multica Native Runtime 交接

更新时间：2026-11-16。继续线上工作前仍应查询实时状态；本文中的历史验收只代表对应场景，不代表所有 Native 业务流程均已验收。

## 当前任务与结论

**当前任务：修复 23000 任务列表无法加载。** 数据没有丢失：当前数据库有 18 个议题、5 个智能体、215 条任务运行记录和 7,134 条任务消息。原因是前端构建读取 `_harness_23000` 后缀的 CSRF Cookie，而线上后端实际二进制仍使用未加后缀的 Cookie 名，导致 `/api/issues/table/rows` 和 `/facets` 请求缺少 `X-CSRF-Token` 并返回 403。只清理浏览器缓存无法修复部署产物不匹配。

已重新构建并单独部署 23000 backend；frontend、数据库和 13000 实例未重启，未执行数据写入或迁移。构建脚本 [deploy/harness/build.sh](deploy/harness/build.sh) 增加了最终二进制 Cookie namespace 断言。全新隔离浏览器登录后拿到正确的后缀 Cookie，任务行和 facets 请求均带 CSRF header 并返回 HTTP 200；`/readyz` 与 backend health 正常。**用户自己的浏览器尚未在本次后端修复后重新清除 23000 站点数据并登录验收**，这是任务列表故障当前唯一待确认项。清理范围仅限 `http://172.16.66.249:23000` 的站点数据，不要影响 13000。

本次沿用了镜像版本标签 `harness-compaction-recovery-20261114t040048z` 并重建 backend 镜像；11 月 14 日原 `release.json` 记录的是旧 backend digest，不能用它核验本次后端产物。下次发布前应使用新的唯一版本标签并生成对应发布证据，避免复用标签造成回滚和审计歧义。

**11 月 14 日 Native 摘要恢复发布（历史发布背景）。** 版本标签为 `harness-compaction-recovery-20261114t040048z`；发布验收时 API、web 和 Native daemon 在线，13000 的四个容器未变化。摘要默认输出预算 65,536；仅明确输出耗尽或空回复能共用一次受限重试，失败不提交摘要。真实隔离任务复用了失败运行的 62 条持久消息和 pinned `glm-5.3-flash`，摘要及三次执行调用均 HTTP 200，读取本地验收文件并完成答复；原始消息保持完整。没有重试或写回原生产任务，也未开展训练/标注业务。细节见 [摘要恢复实现与验收](docs/engineering/native-context-compaction-solutions-20261114.zh.md)。

修复同时加入 131,072 的默认第二次摘要额度上限；模型能力、上下文余量、十分钟总期限、准入、活动 claim 和 CAS 保存仍受检查。上下文压缩前缀现在包含简洁摘要指引；精确重复的大附件列表仅在模型可见投影中引用后一次完整结果，不改写持久历史。纯文本 provider usage 可跨 daemon 重启恢复，指纹绑定模型部署、能力、工具、输出预算及原消息前缀，不匹配则保守估算。运营配置可用 `MULTICA_NATIVE_COMPACTION_POLICY_JSON` 覆盖 `max_output_tokens` 与 `retry_max_output_tokens`；当前生产使用代码默认值。

最新诊断（2026-11-14）：用户报告任务 `01a1d7cd-0d8a-78ca-a89f-48d66323056a` 压缩失败。已确认本次模型配置为 512,000 上下文 / 256,000 输出，但摘要通道仍固定最多 2,048；上游 HTTP 200、input 84,179 / output 2,048、`termination=length`，平台映射为 502。高输出预留使压缩阈值降至 203,980，恢复历史不含工具定义就估算为 254,223，启动即进入压缩。本次只排查，未修改实现、线上配置或重试任务；离线回放及历史保留检查完成。详情见 [摘要输出耗尽排查](docs/engineering/native-context-compaction-output-limit-20261114.zh.md)。

此前源码研究：deepseek-harness 的摘要默认额度为 65,536，遇到 `max-tokens` 仍拒绝不完整摘要；Codex 所检查的 Responses 请求没有固定小额度，遇到 `ResponseIncomplete` 不做普通重试。两者均未发现摘要截断后自动翻倍预算。源码快照和实现依据见 [摘要恢复实现与验收](docs/engineering/native-context-compaction-solutions-20261114.zh.md)。

本轮用户进一步要求对齐 deepseek-harness 默认值并优化三处运行机制。已在源代码中实现：新模型默认上下文 1,000,000 / 最大输出 256,000；临时配额不足时在请求发送前等待，保留检查点和已完成工具；附件分页与重复大段读取投影去重；保留安全终止原因、输出预算和失败响应用量。工具参数/工具数仍为 64 KiB / 128。详见 [默认值与恢复说明](docs/engineering/native-runtime-defaults-and-recovery.zh.md)。

前一发布 `harness-runtime-recovery-20261114t013653z` 的验收如下；其后已由本次上下文压缩发布取代。当前发布 browser 登录、刷新、新模型默认值（1,000,000 / 256,000 / 65,536 / 128）验证通过，没有保存模型；已有模型记录保持原配置，数据库迁移集合未变。此前及本次发布切换都核对了 13000 实例未变化。

切换前确认任务、模型调用和会话租约空闲，独立作业服务全部 namespace 无活跃作业。数据库、附件、旧 daemon 和部署环境均已备份并校验，旧镜像保留。证据目录：`.multica/harness-deploy/rollout-runtime-recovery-20261114t013653z/`，含 `release.json`、`verification.json`、`ui-verification.json`、`backup-checksums.json`、构建日志和切换脚本；其中含私有数据，不得提交或输出。

下文 11 月 13 日线上验收和 11 月 14 日 08:12 失败快照是历史记录。错误账本排查见 [运行错误分析](docs/engineering/native-runtime-errors-20261114.zh.md)。原生产任务 `01a1d7cd-0d8a-78ca-a89f-48d66323056a` 没有被重试或改写；本次真实模型验收使用隔离测试任务及独立 checkpoint。

用户持续要求完善 Multica Native Runtime，并明确要求“修复并根据实际的任务测试通过”。本轮已按该要求完成隔离真实模型任务验证和生产部署；任务重建报告位于私有 rollout 目录，不能提交或输出原始检查点。

11 月 13 日已完成附件、模型准入、按需视觉输入、原图下载和队长静默结束修复，并部署到 **23000**。使用 YANG-13 的真实图片和当前 GPT 模型完成了实际验收。

**仍待单独排查的 Native 运行问题：** 11 月 14 日记录到 `native model quota exceeded` 和 `native model response incomplete; no partial tool calls were executed`。这两项没有在 11 月 16 日的 CSRF 修复中重现或处理；摘要恢复真实任务通过也不能证明它们已修复。后续应分别取失败运行、模型调用和配额账本证据诊断，不要与任务列表 CSRF 或摘要压缩混为一谈。

## 工作区与协作约束

- 路径：`/home/hdzk/YangS01/harness/multica`。
- 分支：`feat/multica-native-runtime-20261110`；当前 HEAD：`9582cc912`。
- 工作区存在大量已授权开发的未提交修改和新文件，涵盖此前通用能力建设及本轮修复。部署使用这些工作区代码；HEAD 本身不包含全部部署内容。不要 reset、clean、重新拉取覆盖或将不明修改视为垃圾。
- 用户要求单智能体模式：主智能体独立研究、实现、审查和测试，不创建或调度子智能体，不通过其他 AI CLI 委派。
- 遵守根 [AGENTS.md](AGENTS.md)。排查采用 `diagnosing-bugs` 的复现、证据、回归验证流程；不要仅凭错误文案推断模型或数据有问题。
- 密码、令牌、Cookie、部署环境文件及私有发布目录内容不得输出或提交。本文只记录非秘密标识和维护入口。

## 已完成的内容

### 通用能力建设背景

四阶段规划及实现说明见 [通用能力计划](docs/engineering/native-runtime-general-capabilities.zh.md)。已有能力清单与运行前检查、工具预算和 allowlist、本地/远程 Environment 契约、分页文件和结构化数据读取、PDF/Office 抽取、图片输入、终端、持久作业及离线验收集。

这些实现与离线测试不等于真实标注准确率、训练收敛、浏览器业务流程或生产 OS 隔离已经全部验收。不要把四阶段代码完成描述成所有生产业务闭环完成。

### 附件与模型输入修复

1. 附件读取此前受统一 1 MiB 限制，真实 JPEG 约 2.7 MiB，已分离图片与文本/文档预算。
2. 真实图片为 5120×5120，超过旧 20 MP 源图限制。上传图片视觉路径现在支持最多 64 MP 源图、任一边最多 65,535 像素，源字节仍最多 4 MiB；模型输入副本长边超过 2048 时按比例缩放，原始存储对象不变。
3. JPEG 输出保持 JPEG，PNG/GIF 缩放输出 PNG，GIF 使用首帧；最多两个源图并发解码。工作区 `read_image` 仍有独立的 20 MP 限制，不能与上传附件路径混为一谈。
4. 修复图片字节被纳入文本上下文预算，以及 hydration 后引用与图片重复计数的问题。持久历史只存引用；provider projection 才携带图片内容。
5. 附件失败细分格式、尺寸、视觉能力、媒体预算及上下文预算错误，不再全部显示一个模糊错误。

### 模型配额估算修复

旧代码检测到视觉请求后至少预留整个模型上下文。当前模型配置为 1,024,000，而默认工作区每分钟限额为 1,000,000，导致任何视觉调用在平台内部就被拒绝。

`server/pkg/llm/admission.go` 现在解析 Chat Completions/Responses 的实际图片内容块，在估算副本中剔除图片 URL/base64 传输体，按文本字节、输出预留及每张图片临时 64 Ki token 估算，封顶配置上下文。实际 HTTP 请求不被修改，完成后用 provider usage 结算。没有提高或取消默认配额；这也不是通用精确图片 tokenizer。

### 按需读取与原始数据落盘

- 旧实现强制每个队长/成员回合逐张扫描 85 张图，任务交接后仍不断注入图片分析提示。现议题图片按需读取，不强制全量扫描。
- `multica_read_attachment` 支持按附件 ID 选择图片，成功工具结果转换成下一步视觉输入。可恢复已提交工具结果对应的图片选择，只 hydrate 最近一次选择。
- 议题图片总数没有固定四张上限；**单次模型请求**仍最多四张、图片总字节最多 4 MiB。下载数据集与逐张视觉分析是不同操作。
- 新增 `multica_download_attachment`：API 使用当前运行 claim 与 daemon 授权读取原图，流式写入当前文件/命令工具所在的本地或远程执行环境，不依赖网页登录 Cookie，也不把附件凭据交给模型。
- 单文件下载/导入最多 100 MiB；要求写文件权限和受限相对路径。创建父目录，只发布完整文件，返回路径、大小、SHA-256。目标已存在且内容相同可复用，不同内容拒绝覆盖。
- 远程服务新增 `POST /v1/environment/import`，已经部署。原图不会作为 base64 文本塞进模型上下文。

### 队长静默结束修复

真实重试发现：队长成功记录 `no_action` 后按协议应该静默结束，但 engine 又要求模型回答，空响应被判为失败。

现在只有已确认的 `multica_record_squad_evaluation` / `no_action` 收据才能触发静默结束，并继续检查新输入、作业通知及未结束本地作业。普通空响应、失败收据、`action`/`failed` 评估不能用这条规则掩盖错误。

## 已验证的实际任务

详细记录见 [附件与运行验收](docs/engineering/native-runtime-attachment-acceptance.zh.md)。以下是 11 月 13 日的结果：

| 场景 | 运行 ID | 证据 |
| --- | --- | --- |
| 数据与标注工程师核对原任务 | `01a1d488-c75a-7cf9-bdd7-f8c56ae357a1` | completed；核实 CVAT，报告业务阻塞 |
| 队长下载、命令校验、视觉读取及汇报 | `01a1d49e-6c37-7cb2-b5c5-13b056c68af7` | completed；6 次真实 `gpt-6.1-sol` 调用全部 HTTP 200 |
| 队长等待成员时静默结束 | `01a1d4a7-05df-702d-8f8d-d7b2f14f93ce` | completed；2 次真实调用全部 HTTP 200；最后为已确认评估工具结果，没有多余空回复调用 |

实际图片：附件 `01a1d394-a2bf-721b-8c1c-a44df11710ed`，`230.jpg`，2,812,555 字节。
SHA-256：`316b9120fe388fca8abf83103ef2323b403438aef57692f946c2be6e5cc8df23`。

下载工具返回值、本地 shell 校验、维护方独立文件核验一致。相同原图通过生产作业服务导入远程目录后，远程文件 SHA-256 也一致。远程验收为受控服务导入与文件核验，不应描述成整场远程训练已经跑通。

本地验收文件：
`/home/hdzk/multica_workspaces_harness/yangshuai-036ce852ca1a/yang-13-ef4db235859f/workdir/.multica/acceptance/native-runtime-20261113/230.jpg`。
远程文件相对于作业服务根目录：`.multica/acceptance/native-runtime-20261113/230.jpg`。

模型已描述单张图片的实际可见结构，结果写入原议题。没有声称审阅全部 85 张，也没有发布标注版本或启动训练。

## 当前卡住的问题

### 任务列表：等待用户浏览器确认

后端修复与隔离浏览器验收已通过，用户需要清除 23000 站点数据并重新登录后确认页面恢复。尚未收到该确认；如果仍无法加载，采集此时的新请求状态，不再以旧 CSRF 日志推断。

### Native 运行失败（11 月 14 日快照，线上状态待重查）

2026-11-14 08:12 左右（北京时间）只读检查发现：

| 运行 ID | 智能体 | 创建时间（UTC） | 错误 |
| --- | --- | --- | --- |
| `01a1d765-19fb-700a-947a-2611e494299d` | 队长 | 00:11:29 | native model quota exceeded |
| `01a1d765-0f32-71f6-acc4-b8272e402766` | 数据与标注工程师 | 00:11:26 | native model quota exceeded |
| `01a1d764-940b-75c7-acc3-ed6d6915ff05` | 队长 | 00:10:55 | native model quota exceeded |
| `01a1d760-6ebc-7afb-bc97-29605eb1939f` | 数据与标注工程师 | 00:06:23 | native model response incomplete; no partial tool calls were executed |

这些都属于 YANG-13。第一次查询有两个活跃任务、一个未结束 model_call；随后查询已全部结束为上述失败，说明状态在变化，不是已证明的卡死。不要依据本文的快照直接重启服务或取消新任务。

**该快照只代表 11 月 14 日状态，原因尚未确定，11 月 16 日未重新读取这些任务。** 任务列表 CSRF 修复不涉及模型调用。后续先检查当前任务与账本，再分别诊断 quota 拒绝和 provider 不完整终态；不要沿用过期状态取消或重启任务。可能原因包括长历史估算、分钟累计预算、并发预留、结算或其他限制，必须由调用账本区分。

### 业务前置条件

11 月 14 日工程师报告：CVAT 可访问，但可见的两个任务属于其他议题，不能证明对应本批 85 张数据；未核实本批人工审核、已发布标注版本、meta.json、评测集隔离与同源分组依据。共享发布盘在该运行中没有可验证读取入口。此业务状态也需查询线上最新进展。

这些是业务/配置阻塞，附件通路修复不会自动补齐；不得绕过 HUMAN_REVIEWED 闸门，伪造审阅记录或把下载成功当作可训练数据发布成功。继续业务前应重新核对是否已有新进展。

11 月 14 日状态快照：YANG-12 为 `blocked`，YANG-13 为 `in_progress`。**这不是当前状态；继续业务前必须重新查询。**

## 下一步计划

1. 用户在 23000 清除该站点数据并重新登录，确认议题/任务列表可见；若仍失败，取修复后的请求状态与对应 backend 日志继续定位。
2. 查询实时活跃任务、最新失败、model_call 和 session checkpoint；确认运行状态后再分别排查 quota 及 incomplete response。按失败时间核对全局/工作区/会话并发、每分钟请求及 token 汇总、reserved 与 charged、未结束 lease，并检查历史长度和上下文配置。Acquire 拒绝可能没有 model_call 行。
3. 为两个模型运行错误分别建立回归入口，核对 provider 终态、输出预算和协议边界；依据证据修复，不要先关配额、盲目放大上下文、切模型或无差别重试。
4. 查询标注业务最新进展；确认 CVAT 任务、审阅人、露铜/脏污口径、发布版本与评测集后，才推进训练并核验产物。不得绕过 HUMAN_REVIEWED 闸门。
5. 后续部署使用新的唯一镜像版本并生成匹配的私有发布证据；变更 Native daemon 或远程作业服务前，先核实活动任务和所有远程 namespace 作业并备份。
6. 用户要求交付代码时，再将现有大范围改动按意图梳理、检查和提交；本次没有新建提交或推送。

## 部署与维护入口

| 项目 | 位置或标识 |
| --- | --- |
| 本次目标实例 | `http://172.16.66.249:23000` |
| 当前运行版本标签 | `harness-compaction-recovery-20261114t040048z`（11 月 16 日 backend 已重建，复用了标签） |
| 发布证据状态 | 11 月 14 日 rollout manifest 的 backend digest 已过期；下一次部署需新标签和新记录 |
| 上一套发布记录 | `.multica/harness-deploy/current-runtime-rollout` 指向的目录；普通文本文件，不是 symlink |
| 上一套私有目录 | `.multica/harness-deploy/rollout-compaction-recovery-20261114t040048z/`，不能作为 11 月 16 日 backend digest 证据 |
| Compose 管理 | `deploy/harness/compose.sh`，固定项目 `multica-harness` |
| API / Web / DB / nginx | `multica-harness-backend-1` / `multica-harness-frontend-1` / `multica-harness-postgres-1` / `multica-harness-proxy-1` |
| 数据卷 | `multica-harness_pgdata`、`multica-harness_backend_uploads` |
| Native 用户服务 | `multica-daemon-harness.service` |
| daemon 二进制 | `/home/hdzk/.local/lib/multica-harness/bin/multica` |
| 独立作业服务 | `http://127.0.0.1:23110`，SSH 隧道，不对外发布 |
| 隧道 / 保活定时器 | `multica-jobs-tunnel-harness.service` / `multica-jobs-ensure-harness.timer` |
| 训练容器 SSH | `root@172.16.66.79:10711`，现有专用 SSH key |
| 远程执行根目录 | `/workspace/Labeling-Training-Platform` |
| 作业服务二进制 / 配置 | `/opt/multica-harness/bin/native-jobs` / `/etc/multica-harness/native-jobs.json` |
| 作业状态目录 | `/var/lib/multica-harness-jobs/` |

**13000 是另一个 Multica 实例，必须保持正常。** 不要使用根目录 selfhost 命令或假定 `make down` 可以管理本实例。开发 DB 测试仍使用仓库管理环境，不能混用线上数据库。

当前发布目录中有 `release.json`、`verification.json`、`actual-monitor.json`、`actual-silent-monitor.json`、文件校验结果、构建日志、数据库备份、旧环境和 daemon 备份，以及 `activate.py` 回退/切换脚本。原始附件备份沿前次发布保留；下载最新上传前需重新备份。

远程作业服务升级记录位于前一个目录 `.multica/harness-deploy/rollout-native-attachment-workflow-20261113t103300z/` 的 `job-upgrade.json`、`upgrade-jobs.py`、`native-jobs-before`。平台版本回退不会自动回退这个独立服务；先核实活跃作业再操作。

管理登录凭据保存在私有目录 `.multica/harness-deploy/password-rollout/`，已有验收脚本会从私有文件读取。不要打印文件、Cookie 或环境变量；23000 Cookie 使用独立 namespace。

### 关键对象

- Workspace：`2337a63c-27d3-44aa-9aed-036ce852ca1a`。
- Native Runtime：`183f3b7d-d107-41d1-a606-459ccd28f4a6`。
- 队长：`68422003-68af-4743-8086-c0184cd3326c`。
- 数据与标注工程师：`bd94d4cb-5154-4618-906a-dcd96b398964`。
- YANG-12 数据标注：`01a1c7fd-56ef-7306-a98d-218bad6f1587`。
- YANG-13 模型训练：`01a1d397-62a2-796d-8c08-6e0bfc204161`。
- YANG-13 队长 session：`0d01cd9b-108e-468c-8a17-51e1af68dba2`。
- YANG-13 数据工程师 session：`257c245a-ebd0-45fe-90a0-0c01639fdb13`。
- 上次验收模型：工作区默认 `gpt-6.1-sol`，Responses 协议，配置上下文 1,024,000、最大输出 8192、image_input=true。这些是配置值，不是本轮对提供方实际规格的独立认证；继续前重读配置。

## 检查命令与主要代码

没有全局 Go，使用 `.multica/harness-deploy/go/bin/go`（1.26.9）。缓存目录均在 `.multica/harness-deploy/`。

```bash
export GOCACHE="$PWD/.multica/harness-deploy/go-cache"
export GOMODCACHE="$PWD/.multica/harness-deploy/go-modules"
.multica/harness-deploy/go/bin/go -C server test ./internal/daemon/engine ./internal/daemon/tools ./internal/jobservice ./pkg/llm -count=1
.multica/harness-deploy/go/bin/go -C server test ./internal/daemon -run 'TestNative|TestSilent' -count=1 -timeout=90s
.multica/harness-deploy/go/bin/go -C server vet ./pkg/llm ./internal/daemon/engine ./internal/daemon/tools ./internal/daemon ./internal/handler ./internal/jobservice
git diff --check
```

实际 DB 集成测试必须通过管理环境注入 DATABASE_URL，例如：

```bash
make env-exec ARGS='-- sh -c "cd server && GOCACHE=/home/hdzk/YangS01/harness/multica/.multica/harness-deploy/go-cache GOMODCACHE=/home/hdzk/YangS01/harness/multica/.multica/harness-deploy/go-modules /home/hdzk/YangS01/harness/multica/.multica/harness-deploy/go/bin/go test ./internal/handler -run TestNativeAttachmentsStayWithinRunScopeAndRespectCapabilities -count=1 -timeout=90s -v"'
```

上述相关检查此前通过；具体已运行范围见验收文档。完整前端测试未重跑，生产前端构建通过。此次仅更新交接文档，不重复代码测试。

| 代码 | 职责 |
| --- | --- |
| `server/internal/handler/native_attachment.go`、`native_image.go` | 运行范围附件授权、下载、hydration、视觉副本归一化 |
| `server/pkg/llm/admission.go`、`server/internal/modelcontrol/control.go` | 请求预留与配额账本；新 quota 排查入口 |
| `server/pkg/llm/completion.go`、`server/internal/handler/native_inference.go` | 模型终态、推理授权、错误映射 |
| `server/internal/daemon/engine/engine.go` | 检查点、工具执行、图片选择恢复、静默完成 |
| `server/internal/daemon/native_attachment.go`、`native_business.go` | 附件读取/下载/产物工具、工具 schema |
| `server/internal/daemon/native_backend.go`、`native_prompt.go` | 运行环境装配、按需输入及交付指引 |
| `server/internal/daemon/native_squad.go` | no_action 确认收据及静默结束条件 |
| `server/internal/daemon/tools/attachment.go`、`remote_environment.go` | 本地和远程文件导入契约 |
| `server/internal/jobservice/environment.go` | 远程环境与导入接口 |
| `server/internal/daemon/NATIVE_RUNTIME.md` | 当前运行时行为与限制说明 |

## 踩过的坑

1. **只做健康检查或模拟 provider 测试不够。** 此前实际任务连续暴露了图片尺寸、配额及静默结束问题；验收必须包含原数据、真实模型、工具执行和终态。
2. **同一个模糊错误掩盖多层原因。** 1 MiB、像素、媒体重复计数、上下文和配额是不同层，修一个不代表全部修好。新 quota 不可直接套用旧视觉根因。
3. **请求被调度不等于处理完成。** 旧自动批次曾在推理失败后继续推进，漏读图片。当前按需选择以持久工具结果恢复，不靠内存游标宣告成功。
4. **全量强制扫描会制造重复协作。** 图片在议题中存在不表示每次唤醒都必须视觉审阅全部数据；协调、下载、视觉分析、人工标注和训练必须区分。
5. **HTTP 200 和 completed 不等于业务训练完成。** provider 也可能 HTTP 200 但响应不完整/空输出；任务正常汇报 blocked 可以 completed，不能伪造训练产物。
6. **DB 测试可能静默跳过。** 直接运行 handler 测试且没有正确 DATABASE_URL 时，看到 PASS 不一定跑了 DB 用例；使用 `make env-exec` 并确认输出实际执行子用例。
7. **checkpoint 转移有严格约束。** 工具结果组须先完整提交，再另存图片选择消息；把额外用户消息与工具组一次性提交曾触发 `tool results must be appended as a complete group`。须覆盖两次保存之间丢确认的恢复。
8. **测试模型回调在工作 goroutine 中。** `t.Fatalf` 会结束 goroutine，可能让调用方永远等结果；使用 `t.Errorf` 并返回错误。
9. **本机 Git 2.25.1 不支持 `git init -b`。** 全 daemon 测试有无关 Git 用例失败，不要为此改业务或声称全套通过；记录实际检查范围。
10. **compose.sh 会 source 固定 .env，覆盖调用者版本环境变量。** 构建须先私有备份并更新 `.env` 的 image tag/build version，再显式设置构建版本，校验宿主和镜像二进制版本再切换。
11. **发布记录是文本文件，不是 symlink。** 使用 `cat .multica/harness-deploy/current-runtime-rollout` 读取，不使用 readlink。
12. **独立作业不归平台 daemon 生命周期所有。** 停 daemon 不代表远程训练停止；升级 native-jobs 前检查所有 namespace。服务重启会中断未结算作业，不自动接管或重放。
13. **正式重试可能仍加载已有 Native session。** 某些 rerun 注释描述 fresh session，但实际观察仍使用相同 Native session 并追加历史；以 checkpoint/claim 实际行为为准，不能假定重试清空上下文。
14. **blocked → in_progress 不会自动启动执行。** 上次尝试携带 handoff_note 更新状态后未产生任务；现规则主要处理分配变化或离开 backlog。优先使用正式 rerun/已支持触发接口；不要通过写队列表伪造运行。
15. **表字段别凭印象写。** `native_session` 没有 task_id，需看 active_task_id 或 checkpoint.input_task_id；议题父级字段为 parent_issue_id。model_call 才有 task_id。
16. **不要复制私有发布目录进 Git。** 里面包含密码/令牌/数据库/上传附件。旧验收脚本可能含只能执行一次的断言，不能直接反复运行造成重复任务。
17. **Cookie namespace 必须验最终二进制与实际浏览器请求。** 仅检查改名源码、frontend 静态包、登录成功或 `/readyz` 都不足以验证前后端一致；这次线上 binary 发出未加后缀的 Cookie，导致登录读请求正常但任务 POST 缺少 CSRF header。构建应检查 backend binary，验收应断言 Cookie 名、CSRF header 和 rows/facets 的 200。
18. **发布 tag 与证据必须一一对应。** 本次为了修复复用了 compaction tag，导致已有 rollout manifest 的 backend digest 过期；后续应分配新 tag 并保存新证据，避免覆盖审计语义。

## 本次交接文档核对

2026-11-16 核对了线上任务数据计数、backend health 与 `/readyz`，并用全新隔离浏览器验证登录及议题任务表请求。CSRF 修复已部署；没有改写任务数据、触发真实智能体任务或修改数据库迁移。用户自己的浏览器确认和两项 Native 模型运行失败仍待处理。
