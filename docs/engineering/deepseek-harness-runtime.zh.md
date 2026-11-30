# 内置 DeepSeek Harness

内置 `provider=native` 现在直接封装官方 DeepSeek Harness 0.2.2-alpha.2，分发包包含
Node 24.9.0。Multica 自研执行循环、工具宿主、SQL checkpoint、压缩/恢复引擎、
独立作业服务及其命令和专用 API 已移除。保留运行时 UUID、智能体、议题、聊天、
补充输入、模型配额和预标注等产品接口。

## 构建和安装

在目标 OS/架构执行 `make build`，产物为 `server/bin/multica` 和同目录的
`harness-runtime/`。`make up C=daemon` 会先构建完整运行包。开发构建需要 Go、
Node、npm、tar 和网络；执行任务使用包内 Node，不依赖用户安装的 DSH 或 AI CLI。

`packages/harness-runtime/package-lock.json` 是便携分发包的独立 npm 锁；仓库开发
依赖由 pnpm 锁管理。构建禁止跨平台选择 native 依赖。跨编译 CLI 或 Desktop 时，
先提供匹配目标的 `packages/harness-runtime/dist/<platform>-<arch>/`，或设置
`MULTICA_HARNESS_PACKAGE_DIR` 指向已构建的目标包。

CLI 发行归档、更新器、安装脚本、Homebrew、Desktop 和后端容器都携带完整
`harness-runtime`。只更新 Go 二进制会导致内置任务明确失败。`MULTICA_HARNESS_DIR`
可指定绝对路径；未设置时读取 CLI 同目录。Linux 包要求 glibc，容器改用 Debian。
官方完整 SDK 的依赖较大，当前 Linux 本地目录约 1.2 GiB；发布归档会压缩。

## 执行边界

已绑定技能及其辅助文件写入工作目录的 `.multica/skills`，由官方 `skill` 工具读取，
沿用现有侧文件归属与清理规则。原图下载通过 `os.Root` 创建相对路径的父目录，
保留路径隔离及已有文件不覆盖的约束。

官方 shell 会移除环境中的凭据，仅允许注册 `DSH_*` 变量。智能体配置的业务环境
通过 `DSH_MULTICA_ENV` JSON 提供；Python 技能脚本先执行
`os.environ.update(json.loads(os.environ.get("DSH_MULTICA_ENV", "{}")))`，再按原变量名
访问 CVAT 等服务。配置仅记录变量名，不记录值；模型网关凭据不传入 shell，受限
预标注任务不提供业务环境。MCP 资源列表为空不能证明外部 API 不可用。

评论触发任务回复当前议题时，`body.parent_id` 必须是本轮触发评论或合并评论 ID。
运行时在请求发出前校验并提示正确 ID，不补填父评论或重投失败写入。

Daemon 负责领取、心跳、并发和进程；官方 SDK 负责模型步骤、工具、JSONL 历史、
checkpoint policy 和恢复。模型通过任务/attempt/dispatch 绑定的标准 Chat Completions
或 Responses 网关调用；供应商密钥留在服务端，沿用模型配额和用量结算。
每次请求重新检查 daemon 凭证、宿主归属、工作区成员、智能体绑定和活动 claim。
模型协议与输出上限必须匹配实际供应商路由；只通过短文本请求不足以验证工具调用。
连接测试通过服务端相邻的完整官方运行包验证文本、工具调用及结果续接；启用图片时
同时验证原图和工具返回图片。每次请求最多三分钟，不重试或执行业务任务，全部请求
计入工作区配额。声明的上下文、输出容量上限及大请求上传速度仍需核对供应商限制。
网关按显式配置转发，不自动转换协议或压低预算。已知官方模型错误码映射为固定
错误提示，供应商原始错误正文、未知错误码及其中的凭据不进入任务结果。

产品配置只保留 `write_files`、`shell`，受宿主
`MULTICA_NATIVE_ALLOW_WRITE` / `MULTICA_NATIVE_ALLOW_SHELL` 上限约束。官方 file/shell
sandbox policy 执行只读或工作目录写入策略。它不提供独立 OS 用户或租户隔离。
每次恢复都会重新应用当前权限。旧 remote environment/services 配置明确报错，
设置页显示替换提示，只有显式保存才清除旧配置。

平台业务走普通受权限检查的 API，由本次运行的 MCP 暴露 `multica_request`、附件
读取、工作目录内原文件下载和产物上传。模型网关凭据与 `mat_` 业务凭据分开；
更新议题使用 `PUT /api/issues/{id}`，并在 `body` 中明确提供变更字段。
MCP 在发送前拒绝缺失、null、空对象或非对象请求体，返回固定的字段示例和
“请求未发送”提示；不猜测状态或自动补齐字段。读取当前议题、修正参数和确认
更新结果由智能体完成，不自动重投失败写入。
只有业务凭据显式转发到官方子进程，模型凭据被上游环境清理移除。业务请求不跟随
重定向，不向模型开放凭据管理接口。非 UTF-8 文档不冒充已读文本。
单次运行最多四个输入附件，图片原始字节合计最多 4 MiB；模型请求包含历史与图片
编码后最多 32 MiB。自定义 stdio MCP 不得覆盖 `DSH_*` 或 `NODE_OPTIONS`。

普通模型请求的图片 Base64 总量限制为 4 MiB。超出时由官方适配器记录
`image/offload`，将最早的图片出现位置替换为包含只读附件路径的文本；原图、文本与
工具结果保留，恢复会话后仍应用该选择，需要时可重新读取图片。图片分辨率与单图
编码目标保持上游默认值。只能提交结果的受限预标注无法重新读图，保留上游图片预算。
模型请求首次失败后最多重试一次；连接测试仍不重试。服务端在额度准入后单独限制
连接与上传阶段为 60 秒，请求完整发出后停止该计时，不缩短模型推理或流式输出。
上传未完成返回 HTTP 408 `model_upload_timeout`，不重投业务工具或整个运行。

关闭上游 subagent、运行内 schedule、插件安装、HMR、全局用户配置合并和交互审批。
预标注只开放原输入与 schema 校验的提交工具，禁用文件、技能和平台管理工具。
上游后台 shell 作业归本次运行管理，取消/结束后清理；没有跨运行持久作业服务。

## 会话与补充输入

会话位于 `<workspaces>/.harness/<workspace>/<agent>/<scope>/sessions`，不随工作副本
GC 删除。聊天、议题和预标注分别使用各自 scope。每次启动使用新的私有配置目录，
退出后删除启动配置与临时凭据；历史完全由官方 JSONL 管理。

恢复必须同时拥有本机 JSONL 文件和对应官方 session ID；仅有 ID 无法跨机器恢复。
缺失会话明确失败，不自动新建。恢复后工作目录切换为当前任务的工作副本。
跨机器迁移需要在停止相应运行后复制整个 scope，并保护其中的内容和附件。

成功要求最新 `completed` turn outcome、官方 `session/wait` 和对应成功 flush 回执
同时满足。零退出码、产生文本或收到 prompt receipt 均不足以判定成功。
补充输入在官方 prompt 回执后确认；传输中断造成的未知结果不自动重投。
取消先尝试 SDK shutdown，再停止整个进程组或 Windows Job Object。

## 从旧实现切换

1. 停止新的内置任务派发，排空所有 native `running`、`dispatched`、
   `waiting_local_directory` 运行，再停止旧 daemon 和旧独立作业服务。运维应核对
   服务已提交命令的真实进程、日志和产物；代码变更不会操作远端服务。
2. 备份数据库、上传文件、工作副本、旧 session/journal/job 数据以及部署配置。
   确认旧 session lease 已过期。不要把旧队列自动重投到新执行器。
3. 部署服务端并按正常迁移流程执行 604。迁移遇到未排空运行或活动 lease 会拒绝。
   它将 `native_session` 改名为 `retired_multica_session`，清除 native task/chat
   的旧 session 指针，并将 native 运行未确认的 `delivering` 补充输入标记为失败。
4. 安装完整 CLI/运行包并重新注册 daemon，新能力标识为 `deepseek-harness-v1`。
   旧 daemon 的 `native-runtime-v1` 无法领取新运行。确认工作区模型已启用，显式
   替换旧环境/服务配置后再开放任务。
5. 使用本地假模型验证恢复、只读限制和取消清理，然后按部署授权进行业务验收。

归档数据不参与执行、模型历史或 workspace 运行清理。运维应按数据保留要求导出并
显式清理 `retired_multica_session` 及旧本地文件；删除工作区后也要处理该归档。
604 的 down 只恢复表名和门禁列，不重建已清除的指针或输入状态。完整回退需要
维护窗口和切换前备份，不能仅执行 down 后重放任务。

## 验证

在仓库根目录构建完整包，再使用本地假模型验证官方 SDK。以下命令不会访问真实模型账号：

```bash
make build
cd server
MULTICA_TEST_HARNESS_DIR="$PWD/bin/harness-runtime" go test -race ./pkg/agent -run TestHarnessDistribution -count=1
MULTICA_TEST_HARNESS_DIR="$PWD/bin/harness-runtime" go test -race ./internal/modelprobe -count=1
go test -race ./pkg/harness ./internal/daemon -run TestHarness -count=1
go test -race ./internal/daemon/execenv -run 'TestNative|TestPrepare|TestReuse' -count=1
go vet ./pkg/agent ./pkg/harness ./internal/daemon/...
```

分发包测试覆盖 JSONL 落盘和新进程恢复、文件权限、取消清理、技能加载、业务环境与模型
凭据边界、MCP、Responses、图片输入及受限预标注提交。默认回归验证 SDK/RPC 错误、
flush 回执、补充输入、业务 API 参数和工作目录文件边界。服务端数据库测试另覆盖模型
快照、注册/领取授权、工作区清理和预标注状态机；按根 AGENTS.md 使用管理环境运行。
跨平台打包与运行由发行流水线在对应 OS/架构验证，交叉编译不能替代目标平台运行。

生产操作说明见 [部署指南](../../deploy/harness/README.md)。当前部署与测试证据保存在
被 Git 忽略的 `.multica/harness-deploy/`；历史故障过程不作为现行执行规范。
