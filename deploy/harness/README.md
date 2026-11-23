# 当前源码的独立部署

访问地址：<http://172.16.66.249:23000/login>

直接通过 IP 和端口访问，不依赖 DNS 或跳转域名。访问电脑需要能够连接该内网。
本部署的认证、CSRF、登录标记和工作区 Cookie 统一使用 `_harness_23000` 后缀，
可以在同一个浏览器中与 `13000` 实例分别登录，并同时保持登录状态。
升级后需在 `23000` 重新登录一次，之后正常刷新页面即可。

## 管理

在仓库根目录运行，始终使用此包装脚本，以固定项目名和配置：

```bash
deploy/harness/compose.sh ps
deploy/harness/compose.sh logs --tail 100 backend
deploy/harness/compose.sh up -d --wait --wait-timeout 300
deploy/harness/compose.sh restart
deploy/harness/compose.sh down
```

`down` 保留数据库和附件卷。容器设置了 `unless-stopped` 重启策略。
上述命令只管理 `multica-harness`，现有的 `multica` 项目由其原配置管理。
不要在本部署上直接运行根目录的 `make selfhost` 或 `make selfhost-stop`，
它们默认使用旧实例的项目名 `multica`。

## 登录和邮件

当前没有配置 SMTP、Resend 或 Google OAuth。按本实例的使用要求，已设置
`APP_ENV=development`。使用用户名和密码注册，邮箱可选，不使用验证码。
旧账号请由管理员按原用户 UUID 初始化用户名和密码，参见[账号设置](../../apps/docs/content/docs/auth-setup.zh.mdx)。

本实例原账号已初始化为 `admin`，保留原用户 UUID、工作区成员身份和历史。
初始随机密码保存在仓库内
`.multica/harness-deploy/password-rollout/existing-account-password.txt`，权限为 `0600`。
请从服务器读取该文件，不要将其纳入 Git 或部署日志。

如需发送邮件，在本目录 `.env` 中设置项目支持的 `SMTP_*` 或
`RESEND_API_KEY` / `RESEND_FROM_EMAIL`，然后执行：

```bash
deploy/harness/compose.sh up -d --no-deps backend
```

密钥保存在权限为 `0600` 的 `.env` 中，未纳入 Git。请保留该文件，尤其是
`JWT_SECRET`、数据库密码和 `MULTICA_VCS_SECRET_KEY`。当前为内网 HTTP 入口；
如需公网使用，应先配置自己的域名和 HTTPS，并同步更新 `.env`
中的访问地址及 nginx 的域名配置。

## 隔离与验证

- Compose 项目：`multica-harness`。
- 当前发布：`harness-preannotation-20261119t033740z`。后端、前端和 Native 守护进程
  均来自当前 checkout，页面、API 与运行时版本一致；独立作业服务保持原进程。
- 数据卷：`multica-harness_pgdata`、`multica-harness_backend_uploads`。
- 网络：`multica-harness_default`。
- 唯一发布端口：内网地址和 loopback 的 `23000`；PostgreSQL、API 和前端容器均未单独发布端口。
- 数据库、JWT 和集成加密密钥独立生成。
- Cookie 名称在后端源码副本和前端镜像构建时统一隔离；更新时须使用本目录
  的构建脚本和 Dockerfile，以保留 `_harness_23000` 命名空间。

```bash
curl --noproxy '*' -fsS http://172.16.66.249:23000/readyz
```

应返回数据库和迁移检查均为 `ok`。构建日志和部署前容器快照位于
仓库内被忽略的 `.multica/harness-deploy/`。

2026-11-19 已部署平台托管的 CVAT 预标注批处理基础设施：逐图/逐裁片数据库状态、租约续跑、受限 Native 视觉运行、结构化幂等回执、CVAT 异步导入轮询与回读验证、进度及控制 API。迁移 `595–603` 已应用。23000 readiness、登录/Cookie 隔离、任务/运行/预标注查询、四容器健康、Native runtime 版本和数据库索引有效性均已核验；已有模型配置和任务记录未变，13000 及其他 72 个容器未重启。预标注 CVAT 连接仍为空，未启动真实模型或业务任务，因此本次部署不代表 task 391 已运行预标注。CVAT 2.18 的读写间并发修改保护仍需通过独立且禁止人工编辑的 task 或支持条件写入的端点解决。备份、版本哈希及验收证据位于 `.multica/harness-deploy/rollout-preannotation-20261119t033740z/`。

## 备份和更新

2026-11-18 已发布 Native 图片批次历史校验修复。运行
`01a1ec46-66ff-7433-9373-cf1b3315fb3a` 的 checkpoint 保存在累计到第 5 个图片批次时，
触发了原本只应约束单次模型请求的 4 张图片限制。现在完整 checkpoint 可保留跨批次图片引用，
单次推理请求仍最多发送 4 张，并继续受 4 MiB 图片字节上限约束。新增请求、checkpoint 和
HTTP 保存回归通过，`llm`、`agentstate` race 测试及 handler 数据库 race 测试通过。
23000 新版本 readiness、四容器健康、登录/Cookie 隔离、任务/运行 API、前端及 Native 版本核验通过；
迁移、模型配置、运行记录、限额、独立作业和其他实例未变。失败任务没有重试，未调用真实模型。
发布证据位于 `.multica/harness-deploy/rollout-native-image-history-20261118t015200z/`。

2026-11-18 已发布 Native checkpoint 摘要授权修复。运行
`01a1ebf8-8144-7a64-b4cb-8932812dee67` 的日志确认，摘要 watcher 将完整历史中的最新图片引用误判为
`checkpoint_history` 授权撤销，并在约 2 秒后取消模型请求。摘要现在只校验当前任务 claim 与 session lease；
普通推理仍校验图片历史及 payload。相关 race 回归通过。23000 新版本 readiness、四容器健康、登录与
Cookie 隔离、任务/运行 API、前端和 Native 版本均通过核验；迁移、模型配置、运行记录、限额、独立作业
及其他实例状态未变。没有重跑失败业务或调用真实模型。数据库、附件、旧环境和守护进程备份及验收记录位于
`.multica/harness-deploy/rollout-native-compaction-auth-20261118t005409z/`。

2026-11-17 已发布默认 token 配额调整：全局和工作区每分钟 token 限额默认关闭，
`MULTICA_LLM_LIMITS_JSON` 中对应字段设为 `0` 关闭、正整数启用；并发 16/4、
每分钟请求 600/60 和用量记账继续执行。四个容器健康，版本一致，原账号登录
及任务/运行 API 读取通过；迁移、模型配置和任务状态未变。数据库、附件、
旧环境及 daemon 备份、构建和验收证据位于
`.multica/harness-deploy/rollout-token-budgets-20261117t060001z/`。
13000 及其他 55 个运行容器未重启，独立作业服务和隧道未更换。本次未重跑业务，
附件上下文预算错误仍需独立修复。详见[默认值与恢复说明](../../docs/engineering/native-runtime-defaults-and-recovery.zh.md)。

2026-11-14 已发布默认值与恢复优化，详情见 [实现与验证说明](../../docs/engineering/native-runtime-defaults-and-recovery.zh.md)。新建模型默认上下文 1,000,000、最大输出 256,000；工具参数/工具数保留 64 KiB / 128。已有模型配置不自动覆盖。临时配额等待、附件分页及重复历史投影、终止原因和失败用量诊断均已部署。

本轮真实模型验收使用隔离任务复现原失败运行的 62 条持久消息，摘要及三次执行调用均成功，任务完成且原检查点历史未变；没有重试或改写原生产任务。容器健康、版本一致、Native 在线、浏览器登录/刷新与默认值均通过验证。数据库和附件备份、旧 daemon、旧环境、构建与切换日志及验收证据位于 `.multica/harness-deploy/rollout-compaction-recovery-20261114t040048z/`；当前指针为 `.multica/harness-deploy/current-runtime-rollout`。数据库迁移集合保持不变；13000 容器与独立作业服务未重启。其他运行中出现的配额超限和不完整响应属于独立待排查问题，不在本次摘要恢复验收范围内。

2026-11-16 授权 watcher 修复在隔离候选数据库中对真实失败运行的 33 条历史执行摘要压缩，真实模型调用 HTTP 200，耗时 59.16 秒，checkpoint version 60→61；没有运行原任务的业务工具。随后部署 `harness-native-watch-20261116t084139z`，readiness、四个实例容器、Native daemon、迁移集合、模型配置及其他 72 个容器检查通过。生产原失败运行仍保持 failed，未创建生产重试。诊断、验收和发布证据见 [Native 授权 watcher 优化](../../docs/engineering/native-inference-authorization-watch-optimization.zh.md) 与 `.multica/harness-deploy/rollout-native-watch-20261116t084139z/`。

数据库备份：

```bash
deploy/harness/compose.sh exec -T postgres pg_dump -U multica_harness -d multica_harness > multica-harness.sql
```

附件位于 `multica-harness_backend_uploads` 卷，需要与数据库及 `.env` 一起备份。
更新源码后，在 `.env` 中设置新的 `MULTICA_IMAGE_TAG` 和 `MULTICA_BUILD_VERSION`，
再执行（构建版本应与 `.env` 中一致）：

```bash
MULTICA_BUILD_VERSION=harness-<version> deploy/harness/build.sh
deploy/harness/compose.sh up -d --wait --wait-timeout 300
```

backend 启动时自动迁移本实例的独立数据库。
本目录的构建脚本也打包 `account-admin` 和 `native-migration` 管理工具。

2026-11-07 更新前的数据库、附件及环境配置备份位于
`.multica/harness-deploy/password-rollout/`，分别为 `database-before.dump`、
`uploads-before.tar.gz` 和 `env-before-20261107T004617Z`，均为 `0600`。
旧版镜像标签 `b115ec80f` 保留。认证数据库的回退约束见
[账号迁移说明](../../docs/engineering/password-accounts.zh.md#回退约束)。

本机 Docker Hub 下载受限，因此部署使用专用构建文件：前端使用本机缓存的
Node 22 Debian 镜像（按 digest 固定），并安装 Debian TLS 更新；后端使用
经 SHA-256 校验的 Go 1.26.9 工具链在本地编译，再打包进项目使用的 Alpine
运行环境。Go 工具链和缓存均位于 `.multica/harness-deploy/`，不会安装到
系统目录。Go 依赖通过 `goproxy.cn` 下载，保留 Go 的校验机制。

前端构建保留项目锁文件，并补充拷贝根目录依赖声明引用的移动端补丁文件；
没有引入移动端应用构建。构建依赖 curl、tar、Git、Docker 和 Linux x86_64。

## Native 与独立作业服务

23000 实例的 Native 守护进程由用户单元 `multica-daemon-harness.service` 管理，
二进制位于 `~/.local/lib/multica-harness/bin/multica`。宿主策略允许的作业服务源地址为
`http://127.0.0.1:23110`，五个智能体通过现有外部服务配置使用 `persistent_job`。
各自的 `JOBS_TOKEN` 通过平台环境变量 API 保存，令牌不进入任务或模型提示。
该接口带权限检查和审计；环境变量沿用现有 JSON 数据库存储，没有增加静态加密。

执行节点为现有训练容器 `172.16.66.79:10711`，工作目录为
`/workspace/Labeling-Training-Platform`。作业服务使用该容器既有的 root 执行身份，
namespace 只隔离 API 可见范围，不隔离文件权限。文件位置：

- 二进制：`/opt/multica-harness/bin/native-jobs`。
- 私有配置：`/etc/multica-harness/native-jobs.json`（0600）。
- 状态、日志及监督进程锁：`/var/lib/multica-harness-jobs/`（0700）。
- 每个 namespace：最多 4 个并发作业、256 条准入记录、每个作业 64 MiB 日志。

容器没有 systemd，使用[容器监督脚本](native-jobs-container-supervisor.py)，安装为
`/opt/multica-harness/bin/native-jobs-supervisor.py`。监督进程脱离 SSH 会话，
文件锁保证重复 `ensure` 不替换已有服务。宿主用户定时器每分钟执行一次 `ensure`，
用于在容器重新启动后恢复监督进程；需要容器保留上述文件。
服务异常退出后监督进程重启服务，但未结算作业标为 `interrupted`，不接管或重跑命令。
核验残留进程后再决定下一步，不能把进程监督理解为训练恢复。

服务在执行节点仅监听 `127.0.0.1:23110`。宿主用户服务建立同端口的私有 SSH 隧道，
没有对外发布作业端口。维护命令：

```bash
systemctl --user status multica-daemon-harness.service
systemctl --user status multica-jobs-tunnel-harness.service
systemctl --user status multica-jobs-ensure-harness.timer
systemctl --user show multica-jobs-ensure-harness.service -p Result -p ExecMainStatus
curl --noproxy '*' -fsS http://127.0.0.1:23110/healthz
```

API 或 Native 守护进程重启不会停止独立作业；停止隧道只会断开访问。
升级或停止作业服务前，先检查各 namespace 的运行作业。它自身的正常关闭会取消托管进程。
回退平台版本时保留服务和私有配置，先核验全部作业，再恢复旧智能体配置和环境变量。
完整接口、凭据规则和生命周期见[独立作业服务说明](../../docs/engineering/native-job-service.zh.md)。

独立作业服务的部署证据、数据库备份、原守护进程、原 `.env`、原智能体配置和环境变量保存在私有目录
`.multica/harness-deploy/rollout-nativereliability-20261109t235709z/`。
其中包含密钥，不要纳入 Git 或公开日志。

当前版本补齐 Native 的任务状态与父任务交接指引：推进工作时设为 `in_progress`，
交付后设为 `in_review`，并在父任务中引用证据、明确 @实际负责的小队或智能体。
`done` 仍由人工验收；`child_done` 仍是阶段关闭或全部子任务关闭后的屏障。
这些指引通过既有工具执行，没有增加自动验收或强制交付校验。队长的 `no_action` 评估取得平台确认后可静默结束，不再额外请求空模型回复；新增输入、作业通知或未结束的本地作业仍需处理。
部署过程不自动补发历史通知；本次运行验收使用 YANG-13 的实际图片和正式工具，
下载、视觉读取及队长静默结束均已验证，详见[附件与运行验收](../../docs/engineering/native-runtime-attachment-acceptance.zh.md)。
运行时约束见 [Native 执行说明](../../server/internal/daemon/NATIVE_RUNTIME.md)。

前一附件与运行验收版本的数据库和附件备份、旧 daemon、构建日志、切换脚本及验证结果位于
`.multica/harness-deploy/rollout-native-runtime-acceptance-20261113t110015z/`；当前摘要恢复发布的证据见
`.multica/harness-deploy/rollout-compaction-recovery-20261114t040048z/`。
当前运行时部署记录由 `.multica/harness-deploy/current-runtime-rollout` 指向；
独立作业服务原部署记录仍由 `current-reliability-rollout` 保留。

当前 Native Runtime 提供能力前置检查与按需工具授权，本地和远程执行环境共用文件、命令、终端、作业及产物契约。数据能力包括 CSV/JSON 分页读取、DOCX/PPTX/XLSX 文本抽取、依赖 API 主机 `pdftotext` 的 PDF 抽取，以及受模型能力约束的图片视觉输入。普通议题直属图片会在 Native claim 中以附件 ID 授权，并由 API 从对象存储读取后传给视觉模型，不依赖浏览器 Cookie 或签名下载 URL。议题图片通过 `multica_read_attachment` 按需查看，每次模型请求最多 4 张且总量不超过 4 MiB，不强制每个协作回合重读全部数据；单张视觉图片最大 4 MiB，文本及文档附件读取上限为 1 MiB。普通 ZIP 附件可上传保存，但 Runtime 不会自动解压；通用附件上传上限为 100 MB。

上传图片附件的源图像素上限为 6400 万；长边超过 2048 像素时，API 按比例缩放模型输入副本，原图保持不变。5120×5120 图片可直接参与分析。模型请求只计算转换后的图片，不重复计算附件引用；尺寸、格式、视觉模型能力和预算错误分别报告。工作目录 `read_image` 的源图限制仍为 2000 万像素。

视觉模型请求按文本、输出预留和每张图片临时预算准入，随后以提供方实际用量结算；不会仅因模型上下文配置为 1,024,000 就对每次视觉请求预留整窗。图片选择和工具结果保存在检查点中，重试可恢复已读取的图片引用。原始数据通过 `multica_download_attachment` 按当前任务授权下载到命令工具所在的本地或远程执行环境，单文件最多 100 MiB；下载校验 SHA-256，不覆盖已有的不同内容。下载、视觉分析、人工审阅和训练完成是不同的事实，不能互相代替。

部署会同步更新 23000 后端、前端和 Native 守护进程，并核验数据库迁移、`/readyz`、容器健康检查及 Native runtime 在线状态。旧镜像和 daemon 二进制保留用于回退。部署本身不自动重放历史运行；本次修复验收另行通过正式重试接口启动 YANG-13，验收证据保存在上述私有目录。

当前版本还提供以下能力：

- 智能体页面「设置 → 运行配置」可启用「使用远程执行环境」。现有五个智能体保持
  `local`，没有自动迁移；启用后文件、规则、命令、产物和交互终端共用执行节点工作目录。
  独立作业服务已允许文件写入，实际写入和命令执行仍受智能体与外部服务权限约束。
- 独立作业终态写入系统评论，并按权限及当前运行状态安排后续任务；活跃执行结束前等待。
  不自动设为 `done`，不隐式唤醒队长，不补发历史任务通知。
- 上下文预算利用模型实际用量，压缩时保留完整工具调用组及作业句柄、读取偏移。
- Linux 交互终端支持输入、中断和清理；不支持全屏应用或服务重启后的终端恢复。
  本节点未启用 bubblewrap，执行环境为 `unconfined`，没有新增资源配额。

工作区「设置 → 模型」现在可选择每个模型的 API 协议：`Chat Completions` 或 `Responses`。
`gpt-6.1-sol` 与 `gpt-6-luna` 已配置为 `Responses`，模型地址、密钥、智能体绑定和默认模型不变；
其他模型保留原协议。运行中的任务使用其原配置快照，协议修改从新任务生效。
旧客户端省略协议字段保存时会保留现有选择。

本轮通过两个 GPT 的真实接口验证合成工具调用及模拟结果续接，没有提交训练任务或执行真实业务工具。
上下文摘要使用同一模型协议；Responses 的终态、用量和加密推理回放均有回归测试。
原 `13000` 实例、独立作业服务及既有 namespace、令牌和作业记录保留。
网关本身仍可能返回 502/503，运行时不会因错误切换协议或重新执行工具。


## 部署验证

2026-11-07 密码账号版本验证结果：

- 前后端生产镜像构建成功，前端构建内置的 TypeScript 检查通过。
- 四个容器均为 `healthy`；最新迁移为 `588_user_email_unique_idx`，新增索引有效，
  `/readyz` 的数据库和迁移检查均为 `ok`。
- Chromium 的两项密码账号 E2E 通过：填写与不填写邮箱的注册、即时登录、
  大写用户名登录、错误密码提示及重试。
- 原账号 `admin` 密码登录通过，用户 UUID 和工作区成员身份一致，页面刷新及
  CSRF 会话续期正常；退出后无法读取账号，旧邮箱验证码接口返回 410。
- 登录、刷新和退出保持其他实例的 Cookie 不变；认证 Cookie 使用 `_harness_23000` 后缀。
- 测试账号清理后数据与部署前一致：1 个用户、1 个工作区、1 个成员、5 个智能体、
  5 个议题、22 条任务执行记录、2 个聊天会话。
- nginx 配置检查通过。仅重建本实例前后端，其余 57 个容器启动时间及重启次数未变；
  旧实例登录页、配置接口和后端健康检查均返回 200。
- 备份完整性及 `git diff --check` 通过。构建日志、浏览器结果、容器快照及备份校验值
  保存在 `.multica/harness-deploy/password-rollout/`，部署记录为 `release.json`。

改造代码的完整验证记录见[账号迁移说明](../../docs/engineering/password-accounts.zh.md#验证范围)。
账号迁移版本的验收没有调用真实模型或外部 AI CLI；当前 Native 摘要恢复版本另有真实模型隔离任务验收，证据见 `.multica/harness-deploy/rollout-compaction-recovery-20261114t040048z/`。

## 模型运行配置

在工作区打开 **设置 → 模型**。所有者和管理员可以添加多个兼容 OpenAI Chat Completions 或 Responses 的 API 配置，填写显示名称、API 基础地址、模型标识、可选密钥以及该模型实际支持的能力和限制。首个模型自动成为工作区默认模型。密钥使用本实例的 `MULTICA_VCS_SECRET_KEY` 加密，请保留此加密密钥及数据库备份。

模型列表及新增、编辑窗口提供「测试连接」按钮，按当前地址、模型、协议及密钥检查文本响应、工具调用和模拟结果续接，显示耗时与失败阶段。编辑时密钥留空会复用已保存的密钥；勾选移除密钥则测试无密钥连接。测试最长 60 秒，不自动重试，不保存配置或执行真实任务，会消耗少量 API 配额。图片输入、JSON 输出和上下文上限仍需按提供方文档确认。

连接测试与任务共用限额，用量以 `connection_test` 单独记录；迁移 `594_model_connection_test` 扩展其类型约束。回退镜像时保留该兼容迁移及用量记录，不恢复旧数据库覆盖新数据。

创建或编辑智能体时，可选择工作区中的启用模型，或选择跟随工作区默认模型。模型配置独立于执行电脑，同一个运行时上的不同智能体可以调用不同的模型和 API 地址。执行电脑仍负责文件与工具操作，API 服务负责模型调用。

任务首次读取模型时保存加密配置快照；之后对模型配置、默认模型或智能体模型的修改供后续任务使用。禁用或删除被智能体显式引用的模型前，先调整这些智能体；删除默认模型前，先选择另一个默认模型。

模型能力中的流式工具调用是执行前提。图片和 JSON 输出仅在提供方支持时启用。本实例未预填真实提供方地址或密钥，需在页面中添加实际配置后才能执行模型任务。

原有智能体的运行时迁移及新版守护进程切换结果记录在 `.multica/harness-deploy/models-rollout/`。该目录还保存本次更新前的数据库及环境备份、构建日志和浏览器验收结果。

### Native 执行能力

在智能体的「设置 → 运行配置」中选择文件写入、脚本执行和命名外部服务。
只有运行时所有者可授权这些能力，配置对下次运行生效；未配置的智能体默认只读且不能执行命令。

主机环境变量限定授权上限，修改后重启 `multica-daemon-harness.service`：

- `MULTICA_NATIVE_ALLOW_WRITE=true`：允许在前端为智能体开启工作目录文件写入，包含 `make_directory` 和 `apply_patch`。
- `MULTICA_NATIVE_ALLOW_SHELL=true`：允许在前端开启命令执行。未启用下方隔离策略时，命令具有主机用户权限、可访问网络及目录外文件；长命令以受管理作业运行，等待超时只返回作业 ID，不会终止命令。
- `MULTICA_NATIVE_SANDBOX_JSON={"mode":"workspace_write","network":false}`：可选的本地 Linux 命令与终端隔离策略。`workspace_write` 只允许写入工作目录，`read_only` 将其设为只读并要求智能体无文件写权限；两种模式均需 Bubblewrap 和内核命名空间支持，不满足时对应 Native 运行会失败，不会降级。可用 `read_paths`、`device_paths` 显式添加只读目录或设备。省略该变量时仍为无隔离执行。远程 `multica_jobs` 环境使用作业服务自己的 `limits.sandbox` 配置。
- `MULTICA_NATIVE_HTTP_ORIGINS=https://cvat.example,http://annotation.internal:8080`：允许的外部服务源地址，以逗号分隔。未列出的源地址不可访问。

例如，CVAT 服务名称填 `cvat`、API 基础地址填 `https://cvat.example/api`、认证方式选 `Token`，
凭据环境变量名填 `CVAT_TOKEN`，再在该智能体的「环境变量」中保存实际 token。
不要把 token 放进运行配置、URL 或智能体指令。
服务默认仅允许 GET，开启修改后可使用 POST、PUT、PATCH、DELETE。
`http_request` 仅接受相对 API 路径，不跟随重定向、不自动重试，请求限时 30 秒，响应上限 64 KiB。
大结果应按服务 API 分页获取。外部写入结果不确定时保留明确的未知结果，智能体可继续核验服务端状态，不能盲目重复写入。取消导致的中断会结束本次执行，后续任务仍可核验原调用。

`native_runtime_info` 可供智能体检查本次实际权限、可用服务及应回复的评论。
压缩失败会保留完整历史，并返回可区分的错误代码；已有空白摘要在下次运行时从原始历史恢复。

摘要输出预算独立于模型的普通执行上限，默认 65,536 token。可在本实例的 `.env` 设置
`MULTICA_NATIVE_COMPACTION_POLICY_JSON='{"max_output_tokens":65536,"retry_max_output_tokens":131072}'`。
值必须为正整数，重试上限不得低于首轮上限；无效配置会阻止服务启动。实际请求还受模型最大输出和上下文剩余空间限制。
摘要明确因输出耗尽而截断时，仅在能增加额度的条件下完整重生成一次；空摘要与提额重试共享一次恢复机会和十分钟总时限。
提供方认证、请求拒绝等错误不使用这次恢复机会。截断结果不会保存，也不会重放已完成工具。
成功摘要必须不超过 128 KiB，并使模型可见历史实际缩小。

历史投影可用后一次完全相同的附件清单替代前一次重复数组，但保留各次议题版本、状态等字段；完整原文继续持久保存。
纯文本请求的用量锚点可以跨守护进程重启恢复；模型部署、能力、工具、输出预留或历史前缀不匹配时失效，媒体请求仍使用保守估算。


Native 命令现在参考 DeepSeek Harness 的 shell/jobs 机制：

- `shell` 支持 `run_in_background` 和 `wait_ms`。默认等待 1 秒，最多等待 30 秒；等待期满后原命令继续运行，不重新执行。
- `job_output` 按短作业 ID 查询状态、退出码及日志，用返回的 `next_offset` 继续读取；同一偏移量可重复读取。每次最多 8 KiB；运行时内存保留最近 256 KiB，落盘最多 8 MiB。用 `job_search` 检索早期错误；达到磁盘配额后明确提示缺失，保留有限尾部。
- `job_list` 列出当前会话作业；`job_kill` 停止本地进程树。每个会话最多同时运行 4 个作业、保留 128 条作业记录。
- 本地作业归当前任务执行所有，任务结束、取消或正常关闭守护进程时停止。需要跨任务持续运行的训练应交给远程持久作业管理器，并保留其远程 ID；终止 SSH 不代表远端训练已停止。
- 作业完成通知写入当前执行的模型历史，减少无效轮询；已经读取终态的作业不重复通知。`read_file` 支持按字节偏移分页读取大文本。
- 独立 `native-jobs` 服务可通过名为 `multica_jobs` 的外部服务配置接入，提供 `persistent_job` 的提交、查询、日志检索和取消能力。它的作业独立于 Native 任务和守护进程生命周期。配置、权限与重启边界见[独立作业服务说明](../../docs/engineering/native-job-service.zh.md)，systemd 模板为 [native-jobs.service](native-jobs.service)。
- 作业凭据保存在工作区外的 `.native-results/<workspace>/<agent>/shell-jobs` 私有目录。会话与工具调用共同确定启动身份，重复接收同一调用只返回原作业；重启后未完成记录标记为 `interrupted`，核对远程结果后再决定后续操作。
- 已开始的 shell 调用可从既有作业凭据恢复工具结果；平台业务写入优先读取服务端回执。仍无法确认的历史调用以 `TOOL_OUTCOME_UNKNOWN` 返回模型，允许继续核验外部状态，同组未开始的调用标记为 `TOOL_NOT_STARTED`；旧调用不会自动重放。

### 旧 shell 操作结果核对

`native_tool_outcome_unknown` 表示此前操作结果尚未确认。新版运行时可以闭合工具组并继续核验，但不会把历史未知结果改写成成功或失败。
对于仍未闭合的旧检查点，也可先核对远端进程、日志和产物，确认实际结果，再由工作区所有者或管理员使用容器内 `native-reconcile`：

```sh
deploy/harness/compose.sh exec -T backend ./native-reconcile \
  --session-id <session-uuid> --operator-id <manager-user-uuid> \
  --call-id <shell-call-id> --expected-version <version> \
  --outcome failed --evidence-file /tmp/native-evidence.txt
```

默认只检查输入。确认后增加 `--apply --backup-file /tmp/native-checkpoint-before.json`。
证据文件应记录核验时间、远端作业及日志位置和实际结果，不得包含密钥。
执行时会备份旧检查点并验证版本、管理员成员身份及会话空闲状态；仅记录该 shell 调用的核验结果，不执行命令，也不重新排队任务。
完成后应将证据和私有备份移入部署审计目录。该工具只处理仍未闭合的旧 shell 调用；已经进入模型历史的未知事实不回写，后续核验结果应通过新的观察记录保存。
