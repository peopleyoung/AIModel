# Multica Native Runtime 交接

更新时间：2026-11-17 10:32（北京时间）。Native 服务与容器状态仍是当日 08:00 的核查结果；CVAT task 391 空标注状态与流程配置已核验至 09:53，skill 导入格式说明随后完成回读。提交前相关后端回归检查已重新通过。继续操作前重读相应实时状态。历史验收只代表对应场景，不代表所有 Native 业务流程均已验收。

## 当前任务与结论

**当前运行状态：** 23000 运行 `harness-native-watch-20261116t084139z`，`/readyz`、四个 Harness 容器及 Native daemon 均健康，daemon 与 API 版本一致。数据库迁移集合和已保存模型配置未改变，13000 及其他 72 个容器未受影响。最近核查时无活动运行、模型调用或 session lease；任务总数为 cancelled 4、completed 87、failed 51。发布证据见 `.multica/harness-deploy/rollout-native-watch-20261116t084139z/`。

**当前业务任务：YANG-18「瑕疵检查模型训练」（issue id `01a1e32f-e480-7a34-861a-73e0e59c430d`）仍处于 `blocked`，等待标注与人工审核。** 11 月 17 日已恢复原 CVAT task 391/data 384：经 task backup 确认原先暂存的 30 张与本地原图逐一同哈希，只补传其余 56 张；再次备份核验 86 张文件名、大小和 SHA-256 全匹配后才执行 multipart finish。`create:task-391` 已 finished；最终 size=86、6 个 job（743–748）、标签 562/563，尺寸与 86 张原图一致，标注为空，job 尚未分派。没有训练、评测或绕过 `HUMAN_REVIEWED`。脚本误把 `Upload-Multiple` 的 HTTP 200 空正文当失败，之后重传已暂存的 `001.jpg` 并收到 500；重复登记与 CVAT 2.18 上游唯一约束相符，但没有服务端异常栈可确认异常类型。用户指出最近成功任务为 task 390；在线核对为 85 张、6 jobs，task 391 相比它多出的 `002.jpg` 正好是第 86 张。`标注平台对接` 智能体技能也已更新分阶段 HTTP 判定及恢复步骤。细节与 request id 见[task 391 上传排查](docs/engineering/cvat-task-391-upload-diagnosis-20261117.zh.md)，私有逐文件收据位于忽略目录 `.multica/harness-deploy/cvat-recovery-20261117/`。

**其他待确认项：** 23000 任务列表已有全新隔离浏览器的登录、rows/facets 与 CSRF 验收，但用户自己的浏览器是否恢复尚未确认。Native watcher 修复已部署，不过原生产运行 `01a1e350-428f-7238-8701-114e40bf5ad5` 仍保留失败记录，错误为 `model_response_empty`；候选副本上的真实摘要成功，不能据此声称原运行原因已确定或生产任务已恢复。11 月 14 日记录的 quota 与 incomplete response 也只是历史故障，继续处理前先读取实时任务和账本。

**最新要求与已完成流程修正：用户明确「不需要你来标注，只需要将智能体执行流程整好」。** 默认流程已在 23000 的小队、队长、数据与标注工程师及绑定 CVAT skill 四处保存并回读核验：AI 预标注 → 原图与预标注导入 CVAT → 人工审核修改 → 智能体回收最新修正、校验并发布内部不可变 `HUMAN_REVIEWED` 版本。原先允许直接纯人工的默认路线已改正；不能省略预标注或把媒体上传当成交付。审核后通过任务评论的提及选择器 @数据工程师或 @小队恢复，当前没有 CVAT 审核事件自动接入；证据齐全后无需重复申请已授权的内部发布。仅改指令/skill，未启动智能体、未部署服务；task 391 仍为 86 张、零标注，配置修改前后运行数量一致。本地候选草稿已停止且未导入，不算预标注成果。详情见 [CVAT 智能体数据流程](docs/engineering/cvat-agent-workflow.zh.md)。

**11 月 14 日 Native 摘要恢复发布（历史发布背景）。** 版本标签为 `harness-compaction-recovery-20261114t040048z`；发布验收时 API、web 和 Native daemon 在线，13000 的四个容器未变化。摘要默认输出预算 65,536；仅明确输出耗尽或空回复能共用一次受限重试，失败不提交摘要。真实隔离任务复用了失败运行的 62 条持久消息和 pinned `glm-5.3-flash`，摘要及三次执行调用均 HTTP 200，读取本地验收文件并完成答复；原始消息保持完整。没有重试或写回原生产任务，也未开展训练/标注业务。细节见 [摘要恢复实现与验收](docs/engineering/native-context-compaction-solutions-20261114.zh.md)。

修复同时加入 131,072 的默认第二次摘要额度上限；模型能力、上下文余量、十分钟总期限、准入、活动 claim 和 CAS 保存仍受检查。上下文压缩前缀现在包含简洁摘要指引；精确重复的大附件列表仅在模型可见投影中引用后一次完整结果，不改写持久历史。纯文本 provider usage 可跨 daemon 重启恢复，指纹绑定模型部署、能力、工具、输出预算及原消息前缀，不匹配则保守估算。运营配置可用 `MULTICA_NATIVE_COMPACTION_POLICY_JSON` 覆盖 `max_output_tokens` 与 `retry_max_output_tokens`；当前生产使用代码默认值。

最新诊断（2026-11-14）：用户报告任务 `01a1d7cd-0d8a-78ca-a89f-48d66323056a` 压缩失败。已确认本次模型配置为 512,000 上下文 / 256,000 输出，但摘要通道仍固定最多 2,048；上游 HTTP 200、input 84,179 / output 2,048、`termination=length`，平台映射为 502。高输出预留使压缩阈值降至 203,980，恢复历史不含工具定义就估算为 254,223，启动即进入压缩。本次只排查，未修改实现、线上配置或重试任务；离线回放及历史保留检查完成。详情见 [摘要输出耗尽排查](docs/engineering/native-context-compaction-output-limit-20261114.zh.md)。

此前源码研究：deepseek-harness 的摘要默认额度为 65,536，遇到 `max-tokens` 仍拒绝不完整摘要；Codex 所检查的 Responses 请求没有固定小额度，遇到 `ResponseIncomplete` 不做普通重试。两者均未发现摘要截断后自动翻倍预算。源码快照和实现依据见 [摘要恢复实现与验收](docs/engineering/native-context-compaction-solutions-20261114.zh.md)。

本轮用户进一步要求对齐 deepseek-harness 默认值并优化三处运行机制。已在源代码中实现：新模型默认上下文 1,000,000 / 最大输出 256,000；临时配额不足时在请求发送前等待，保留检查点和已完成工具；附件分页与重复大段读取投影去重；保留安全终止原因、输出预算和失败响应用量。工具参数/工具数仍为 64 KiB / 128。详见 [默认值与恢复说明](docs/engineering/native-runtime-defaults-and-recovery.zh.md)。

**11 月 16 日 Native 授权 watcher 修复已完成并部署。** 修复将授权明确拒绝与数据库等暂时不可用分开处理：撤权立即取消；暂时错误最多容忍连续两轮，第三次仍失败时取消；授权恢复会清零错误计数。最终响应和 checkpoint CAS 的授权边界保持不变，并增加固定原因码日志。`go vet`、相关 Go 包测试及 handler/compaction 竞态测试通过。候选版本用生产快照中的真实失败运行及其 33 条历史调用正式摘要路由，真实模型 HTTP 200，耗时 59.16 秒，56,301 输入 / 887 输出 token，checkpoint version 60→61。候选环境未执行业务工具；生产原运行仍 failed、attempt 1、checkpoint version 58，没有重试。部署及具体限制见 [Native 推理授权监控优化](docs/engineering/native-inference-authorization-watch-optimization.zh.md)。之后生产中又记录 `model_response_empty`，因此取消来源仍未确定，空回复也需独立处理。

前一发布 `harness-runtime-recovery-20261114t013653z` 的验收如下；其后已由本次上下文压缩发布取代。当前发布 browser 登录、刷新、新模型默认值（1,000,000 / 256,000 / 65,536 / 128）验证通过，没有保存模型；已有模型记录保持原配置，数据库迁移集合未变。此前及本次发布切换都核对了 13000 实例未变化。

切换前确认任务、模型调用和会话租约空闲，独立作业服务全部 namespace 无活跃作业。数据库、附件、旧 daemon 和部署环境均已备份并校验，旧镜像保留。证据目录：`.multica/harness-deploy/rollout-runtime-recovery-20261114t013653z/`，含 `release.json`、`verification.json`、`ui-verification.json`、`backup-checksums.json`、构建日志和切换脚本；其中含私有数据，不得提交或输出。

下文 11 月 13 日线上验收和 11 月 14 日 08:12 失败快照是历史记录。错误账本排查见 [运行错误分析](docs/engineering/native-runtime-errors-20261114.zh.md)。原生产任务 `01a1d7cd-0d8a-78ca-a89f-48d66323056a` 没有被重试或改写；本次真实模型验收使用隔离测试任务及独立 checkpoint。

用户持续要求完善 Multica Native Runtime，并明确要求“修复并根据实际的任务测试通过”。本轮已按该要求完成隔离真实模型任务验证和生产部署；任务重建报告位于私有 rollout 目录，不能提交或输出原始检查点。

11 月 13 日已完成附件、模型准入、按需视觉输入、原图下载和队长静默结束修复，并部署到 **23000**。使用 YANG-13 的真实图片和当前 GPT 模型完成了实际验收。

**历史 Native 运行问题：** 11 月 14 日记录到 `native model quota exceeded` 和 `native model response incomplete; no partial tool calls were executed`。没有新证据表明这些错误当前仍在发生；摘要恢复真实任务通过也不能证明它们已修复。若再次出现，按失败运行、模型调用和配额账本分别诊断，不要与任务列表 CSRF 或摘要空回复混为一谈。

## 工作区与协作约束

- 路径：`/home/hdzk/YangS01/harness/multica`。
- 分支：`feat/multica-native-runtime-20261110`；此前开发基点为 `7aecc7c0f`，Native 图片授权与 watcher 修复已整理为 `01da7806f`（`fix(native): preserve image authorization and tolerate transient checks`）。CVAT 流程说明、上传诊断与本 HANDOFF 单独提交。
- 历史部署使用当时工作区代码，提交不代表重新构建或部署。线上智能体指令/skill 保存在数据库，私有配置快照受忽略保护，不随代码提交。不要 reset、clean、重新拉取覆盖或将不明修改视为垃圾。
- 用户要求单智能体模式：主智能体独立研究、实现、审查和测试，不创建或调度子智能体，不通过其他 AI CLI 委派。
- 遵守根 [AGENTS.md](AGENTS.md)。排查采用 `diagnosing-bugs` 的复现、证据、回归验证流程；不要仅凭错误文案推断模型或数据有问题。
- 密码、令牌、Cookie、部署环境文件及私有发布目录内容不得输出或提交。本文只记录非秘密标识和维护入口。

## 已完成的内容

### 本轮已完成

- 2026-11-16 Native 推理授权 watcher 修复、竞态/包测试、候选环境真实摘要验收和 23000 部署均已完成；具体结果及未解决的 `model_response_empty` 边界见上文和[授权 watcher 方案](docs/engineering/native-inference-authorization-watch-optimization.zh.md)。
- Native 图片输入授权修复已于 2026-11-16 部署；图片引用与 payload SHA-256 校验已实现。计划要求的隔离真实图片推理验收仍待完成，摘要验收不等于图片授权验收，详见[图片输入授权修复计划](docs/engineering/native-image-input-authorization-fix-plan.zh.md)。
- 2026-11-17 YANG-18 的 CVAT task 391 已完成 86 张媒体导入和完整性核验，job 743–748 已创建但未分派/标注；上传 skill 已修正。训练/评测及审核发布仍未进行。
- 同日已完成四处智能体流程配置修正及 API 回读：默认预标注必经、人工审核完成证据、评论提及恢复、断点续接与防重复导入、审核后内部发布。配置以外字段保持不变；未做真实标注闭环验收，未触发业务运行。
- 23000 的 CSRF 修复已通过隔离浏览器验证；用户自己的浏览器仍待确认。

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

### YANG-18：task 391 媒体上传已恢复，待智能体预标注及人工审核

- 议题仍为 `blocked`，当前阻塞已从上传故障转为待完成预标注/审核。task 391/data 384 有 86 张原始图片，label id 562（露铜）、563（脏污）；导入 `create:task-391` finished，媒体处理状态 Finished，不代表审核完成。
- 已核实 86 张文件名、大小、SHA-256、图像尺寸与原始 incoming 目录一致。jobs 743–748 分段为 0–14、15–29、30–44、45–59、60–74、75–85，全部 `new/annotation` 且未分派；task annotations 没有 shapes/tags/tracks。
- 根因是脚本将 Upload-Multiple 成功返回的 HTTP 200 空正文误判为失败，因为它错误要求此阶段提供 `rq_id`。首批 30 张已暂存，重传已暂存的 `001.jpg` 后返回 500；恢复时只补了缺少的 56 张。CVAT 2.18 的 ClientFile 唯一约束与重复登记相符，但未取得服务端异常栈确认异常类型。
- 最近成功 task 390 已在线核实为 85 张、6 jobs；task 391 相比其文件集合多出 `002.jpg`，对应本批 86 张。task 390 原上传 HTTP 记录未找到。
- “标注平台对接”智能体技能已更新 Upload-Multiple（HTTP 200，空正文可成功）、multipart Finish（HTTP 202 + rq_id）、暂存盘点及完整性复核规则。
- 后续先由配置后的数据智能体生成 AI 预标注，在既有 task 391 导入并完整回读，再交人工审核修改；不得交付空标注任务让人工从零开始。审核完成后回收最新修正、重新导出和拆分/校验，再发布内部版本；在此之前不要训练或评测。不得重复建 task、覆盖人工修改或绕过 `HUMAN_REVIEWED`。
- 当前无 CVAT 审核完成事件接入。人工完成后须通过对应 Multica 任务评论的提及选择器 @数据与标注工程师或 @模型训练小队恢复；通知是执行触发，不是额外的内部发布审批。只改了配置与 skill，不能声称已建成强制工作流状态机或已验收真实闭环。
- 当前没有可发布的 `HUMAN_REVIEWED` 数据版本、job 分派/审核证据或冻结的 train/val/test 清单。旧 YANG-3/YANG-13 数据版本不适用于本批数据。

### 23000 任务列表：等待用户端确认

修复后的隔离浏览器已验证登录及 rows/facets 请求成功，但用户自己的浏览器尚未确认。仅清除 `http://172.16.66.249:23000` 的站点数据后重新登录，保留 13000 会话。若仍失败，记录新请求状态码和时间，再查对应 backend 日志。

### Native 模型错误：区分已修复机制与未解决结果

- 授权 watcher 优化已部署，自动化测试和候选慢摘要通过；生产运行 `01a1e350-428f-7238-8701-114e40bf5ad5` 仍保留 `failed`，错误映射为 `model_response_empty`，checkpoint version 58。没有重试生产运行。
- 候选副本上的真实摘要 HTTP 200（56,301 输入 / 887 输出 token，version 60→61），证明该历史可在候选环境完成摘要；不证明原生产空响应的原因，也不恢复生产 task。
- 图片输入授权修复也已部署，但隔离真实图片推理验收仍待完成；不要把上述摘要请求当作图片通路验收。
- 11 月 14 日记录的 quota exceeded 与 incomplete response 仍属历史故障，未据此认定当前仍在发生。后续先查实时 task、session、model_call 和 provider termination，再分别诊断空响应、配额拒绝与不完整终态；不要批量重跑或直接扩大配额。

### 业务状态边界

YANG-18 上传阻塞已解决；当前 issue 仍为 `blocked`，原因转为 86 张数据尚未完成 AI 预标注、人工审核和数据发布。task 390 是最近成功的 85 张任务，task 391 已独立验证为同一数据范围增加 `002.jpg` 后的 86 张。不得将旧任务审核状态套用到 task 391。本会话不执行标注、不触发业务智能体，后续执行依用户安排。

## 下一步计划

1. 本次仅修正并核验流程配置，按用户要求不触发标注。后续执行依 [CVAT 智能体数据流程](docs/engineering/cvat-agent-workflow.zh.md)：数据智能体先在 task 391 生成/导入预标注、完整回读并交人工审核 jobs 743–748；人工完成后评论提及恢复，智能体回收最新修正、重新导出、校验并发布已授权内部版本。按来源和近重复组隔离并冻结 train/val/test，人工审核发布前不得训练/评测。
2. 完成 23000 任务列表的用户浏览器确认；失败时采集新请求证据，不沿用旧 CSRF 日志推断。
3. 按[图片输入授权修复计划](docs/engineering/native-image-input-authorization-fix-plan.zh.md)完成隔离真实图片推理验收，核对授权图片进入 provider、checkpoint 保留规范引用，以及越权/篡改图片在 provider 调用前被拒绝。
4. 若继续排查 Native 历史失败，先读取实时 task、session checkpoint、model_call outcome、provider termination、reserved/charged token 与配额窗口；分开处理 `model_response_empty`、quota exceeded 和 incomplete response。不要自动重试原生产 task。
5. 后续部署使用唯一镜像版本和匹配的私有发布证据；变更 Native daemon 或远程作业服务前，确认活动任务及所有远程 namespace 作业并备份。
6. CVAT 流程修正仅更新四处在线配置/skill 与文档，没有改仓库运行时代码；随后按用户要求将此前 Native 修复及本次文档分组提交到本地分支，未推送或重新部署。基础 skill 结构与配置回读检查不能代替真实业务闭环测试；未为此新增运行。

## 部署与维护入口

| 项目 | 位置或标识 |
| --- | --- |
| 本次目标实例 | `http://172.16.66.249:23000` |
| 当前运行版本标签 | `harness-native-watch-20261116t084139z` |
| 当前发布证据 | `.multica/harness-deploy/rollout-native-watch-20261116t084139z/`，含新镜像 digest、备份、切换记录和候选真实摘要验收 |
| 当前发布指针 | `.multica/harness-deploy/current-runtime-rollout` 指向当前活动目录；普通文本文件，不是 symlink |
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

当前发布目录 `.multica/harness-deploy/rollout-native-watch-20261116t084139z/` 中有 `release.json`、`verification.json`、`real-task-acceptance.json`、构建与切换日志、数据库和附件备份、旧环境和 daemon 备份，以及 `activate.py` 切换/回退脚本。原始附件备份沿前次发布保留；下载最新上传前需重新备份。

远程作业服务升级记录位于前一个目录 `.multica/harness-deploy/rollout-native-attachment-workflow-20261113t103300z/` 的 `job-upgrade.json`、`upgrade-jobs.py`、`native-jobs-before`。平台版本回退不会自动回退这个独立服务；先核实活跃作业再操作。

管理登录凭据保存在私有目录 `.multica/harness-deploy/password-rollout/`，已有验收脚本会从私有文件读取。不要打印文件、Cookie 或环境变量；23000 Cookie 使用独立 namespace。

### 关键对象

- Workspace：`2337a63c-27d3-44aa-9aed-036ce852ca1a`。
- Native Runtime：`183f3b7d-d107-41d1-a606-459ccd28f4a6`。
- 队长：`68422003-68af-4743-8086-c0184cd3326c`。
- 数据与标注工程师：`bd94d4cb-5154-4618-906a-dcd96b398964`。
- 当前 YANG-18「瑕疵检查模型训练」：`01a1e32f-e480-7a34-861a-73e0e59c430d`，状态 `blocked`。
- 该任务的独立 CVAT task：`391`；label id `562`（露铜）、`563`（脏污）。
- 历史 YANG-12 数据标注：`01a1c7fd-56ef-7306-a98d-218bad6f1587`。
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

CVAT 配置阶段完成 API 回读、基础 skill 结构、Markdown 引用及 `git diff --check`。随后整理提交时重新运行并通过：engine、LLM、agentstate 包测试，handler 的 `TestNativeInference|TestNativeContextCompaction` 数据库竞态测试（通过 `make env-exec` 注入管理环境，实际执行了合法/篡改图片、撤权、短暂查询故障及 26 秒慢摘要场景），以及 handler/engine/LLM/agentstate 的 `go vet`。未重跑完整后端或前端测试，未启动真实智能体或调用真实模型。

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

1. **验收范围要对应风险和副作用。** 健康检查或模拟 provider 测试不能证明真实模型路径；候选环境可用真实历史做摘要端到端验证。若完整运行可能创建 CVAT 数据或启动外部作业，应先隔离副本或只验证目标接口，不为覆盖率触发重复业务副作用。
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
19. **CVAT 暂存、媒体导入和 job 创建是不同阶段。** Upload-Multiple 成功为 200、空正文，只有 finish 返回 rq_id；size=0 不证明暂存文件不存在。历史 task 354 曾重复上传返回 500，但利用之前暂存文件完成了 45 张导入。不要把暂存成功误判成失败后重传；先查成功历史和原始请求，再判断平台故障。
20. **媒体上传不等于预标注，job 完成不等于人工审核。** 数据侧曾因两条可选路线而直接交空任务；队长、小队与 skill 的阶段要求必须一致。CVAT 媒体 Finished、annotation/completed 或进入 validation/acceptance 都不能单独证明人工审核通过。
21. **写明审核后如何恢复，不能承诺不存在的事件接入。** 当前只配置任务评论提及恢复，没有 CVAT webhook/轮询；审核人在 CVAT 完成后仍须回 Multica 通知。重试读取原 task、人工修改和导入收据，不能重做预标注覆盖人工结果。

## 本次交接文档核对

2026-11-17 CVAT 恢复前核对了 23000 `/api/config`、`/readyz`、四个 Harness 容器、Native daemon 版本、活动任务/model call/session lease 计数、YANG-18 状态和最新评论。之后通过 CVAT task backup 读取 task 391 暂存文件，只补传缺失图片；校验 86 张图片的 SHA-256 后 finish，并回读任务、meta、jobs 与 labels。另将修正后的分阶段上传流程写入“标注平台对接”skill 并 API 回读确认，更新本 HANDOFF 与[独立诊断记录](docs/engineering/cvat-task-391-upload-diagnosis-20261117.zh.md)。

随后按用户要求只修正智能体流程，四处配置更新及回读通过，绑定与其他字段保持不变；补齐人工审核恢复入口、防重复导入及审核后内部发布，见 [CVAT 智能体数据流程](docs/engineering/cvat-agent-workflow.zh.md)。skill 基础结构、Markdown 本地引用与 `git diff --check` 通过。09:53 task 391 仍为 86 张、零标注，配置修改前后运行计数一致；未触发智能体、未分派 job、未训练/评测、未发布数据版本。

用户随后要求提交代码，已将 Native 图片授权与 watcher 代码/回归测试/说明整理为独立提交，CVAT 文档与交接另行提交。提交前重新完成上述后端检查及 45 个本地 Markdown 引用核验；没有推送、重新部署或执行真实业务闭环。
