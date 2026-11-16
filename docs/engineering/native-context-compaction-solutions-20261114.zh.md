# Native 摘要输出耗尽：Codex、deepseek-harness 对照与方案

研究日期：2026-11-14。本文是方案研究，没有修改运行时代码、线上模型配置或重试真实任务。

## 问题边界

本次失败已经确认是摘要请求的输出预算耗尽：上游 HTTP 200，输入 84,179 token，输出 2,048 token，结束原因为 `length`。平台将其映射为 `model_output_limit_exceeded` / HTTP 502。摘要请求被代码限制为 `min(2048, caps.MaxOutputTokens)`，所以提高模型配置中的最大输出不能解除这条限制。诊断及离线回放见 [排查报告](native-context-compaction-output-limit-20261114.zh.md)。

本轮源码对照快照：

- Codex：`/home/hdzk/YangS01/harness/codex`，提交 `4e2dfd2230`。
- deepseek-harness：`/home/hdzk/YangS01/harness/deepseek-harness`，提交 `f3803c9697`。

尝试读取 OpenAI Docs 的 `https://developers.openai.com/codex/config-reference` 返回 HTTP 403。因此下面的实现判断依据本地源码快照，不声称代表所有已发布版本，也不推断未公开的服务端压缩预算。

## 对照结论

| 机制 | Multica 当前实现 | deepseek-harness 快照 | Codex 快照 |
| --- | --- | --- | --- |
| 摘要输出预算 | 固定最多 2,048 | 独立 `maxTokens`，默认等于 `headroomTokens`，即 65,536；可按模型覆盖 | 所检查的 Responses 请求结构没有 `max_output_tokens` 字段，未设置 Multica 式 2,048 上限；远端实际额度不能由此断言 |
| 摘要被截断 | 返回错误，保持原历史 | `max-tokens` 映射为 `MAX_TOKENS`，拒绝不完整摘要 | `ResponseIncomplete` 是终止错误，不进行普通传输重试 |
| 自动增大摘要额度 | 没有 | 默认实现没有；`compactionRetries=1` 不是摘要截断后提额重试 | 所检查路径没有；模型回退也排除 `ResponseIncomplete` |
| 输入超出上下文 | 与摘要输出耗尽使用不同错误码 | 可先裁剪工具结果，再摘要；默认最多一次请求溢出恢复，要求有实际投影缩减 | 本地压缩路径可缩短待摘要历史再试；这是输入溢出恢复 |
| 摘要提交 | 成功校验后 CAS 保存 | 检查摘要比被替代内容更小及选区稳定性后提交 | 所检查的本地压缩路径在完整响应成功后替换压缩历史 |

### deepseek-harness 的具体处理

1. **摘要和普通执行分别配置输出预算。** 通用 DeepSeek 适配器默认上下文 1,000,000、普通输出 256,000；basic compaction 默认摘要上限是 65,536。后者是生成上限，不代表每次都会生成这么长。摘要 provider/model 可以单独指定，也可以继承会话的路由目标。[配置默认值](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/config.ts:75)、[摘要调用](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/summarizer.ts:120)、[适配器默认值](/home/hdzk/YangS01/harness/deepseek-harness/packages/llm/llm-deepseek/src/defaults.ts:6)

2. **仍然拒绝截断摘要。** `finishError()` 遇到 `max-tokens` 抛出 `MAX_TOKENS`，不把已经输出的部分内容当成完整检查点；空文本或只有推理内容也被拒绝。源码测试明确覆盖这些情况。[终止处理](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/summarizer.ts:197)、[回归测试](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/tests/compaction-basic.spec.ts:1615)

3. **默认重试针对不同情形。** `compactionRetries=1` 允许成功摘要后压力仍高时再压缩一次；摘要调用一旦抛错，不会靠这个计数自动重试。`maxOverflowRetries=1` 针对明确的输入上下文溢出，只有检查到持久投影确实缩减才重新请求。摘要错误另有恢复扩展点，但默认不恢复；当前图片扩展只处理明确的图片省略请求，没有处理 `MAX_TOKENS` 或翻倍输出预算。[压力与溢出恢复](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/index.ts:218)、[压力循环](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/index.ts:355)、[摘要恢复扩展点](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/index.ts:462)、[图片恢复条件](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-image-offload/src/index.ts:33)

4. **先减少输入，再调用模型。** 安装了工具结果裁剪插件时，压力达到阈值后先执行无模型裁剪，重新计量后仍超阈值才生成摘要。生成后要求带包装的摘要计量值严格小于被替代内容。[裁剪顺序](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/index.ts:349)、[缩减校验](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/region.ts:418)

5. **压缩失败不一定立即结束运行。** 自动 pre-step 压缩异常会记录警告并继续当前轮；后续若模型确认输入溢出，再尝试有界恢复。模型切换需要压缩却失败时则拒绝切换。这个策略不能理解为“无论是否超窗口都强行继续”。[自动压缩错误处理](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/index.ts:154)

压力公式也有区别：

```text
deepseek-harness:
floor(min(contextWindow × 0.8,
          contextWindow - reservedCompletionTokens - 65536))

Multica:
(ContextTokens - request.MaxOutputTokens - 1024) × 4 / 5
```

对于这次 512,000 / 256,000 的配置，前者阈值为 190,464，后者为 203,980。**只换成 deepseek-harness 的阈值公式，并不会让压缩更晚发生。** 两边的 token 计量也不同：deepseek-harness 有持久事件中的 usage 锚点，无测量时使用字符密度等启发式；Multica 新一轮先按请求 JSON 字节保守计量。不能把字节估算和真实 token 数直接等同，也不应为中文直接照抄字符数除以四。[压力公式](/home/hdzk/YangS01/harness/deepseek-harness/packages/compaction/compaction-basic/src/config.ts:153)、[启发式计量](/home/hdzk/YangS01/harness/deepseek-harness/packages/llm/token-meter/src/estimate.ts:14)、[usage 锚点](/home/hdzk/YangS01/harness/deepseek-harness/packages/llm/token-meter/src/measurement-projection.ts:29)

### Codex 的具体处理

1. **所检查的常规 Responses 请求没有硬塞一个小摘要额度。** `ResponsesApiRequest` 没有 `max_output_tokens` 字段，本地和所检查的 remote v2 压缩路径都通过模型客户端请求。不能由此推断“输出无限”或“服务端自动设为 65,536”。[请求结构](/home/hdzk/YangS01/harness/codex/codex-rs/codex-api/src/common.rs:281)、[本地压缩请求](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact.rs:319)、[remote v2 请求](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact_remote_v2.rs:330)

2. **输入超窗和输出不完整分开处理。** 本地压缩遇到 `ContextWindowExceeded` 时，可以从临时待摘要历史中移除最旧条目后重试；遇到 `ResponseIncomplete` 则直接返回错误，不自动加大预算。压缩历史的替换发生在完整响应成功之后。[错误分支](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact.rs:343)、[成功后替换](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact.rs:425)

3. **remote v2 同样不把输出截断当网络重连。** 处理 `ResponseIncomplete` 时先记录已发生用量，再上抛；通用 `retry_delay()` 对这个错误返回无重试，跨模型回退策略也明确排除它。测试构造了 `reason=max_output_tokens` 的不完整压缩响应。[用量处理](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact_remote_v2.rs:397)、[重试分类](/home/hdzk/YangS01/harness/codex/codex-rs/protocol/src/error.rs:422)、[模型回退边界](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact_model_fallback.rs:15)、[不完整响应测试](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/compact_remote_v2.rs:1247)

4. **压缩触发受模型元数据和配置控制。** 所检查的模型方法默认自动压缩限额取上下文的 90%，显式限额受该值约束；有效窗口另有默认 95% 的比例，运行时还有作用范围、缓冲和回合末策略。这些不等价于 Multica 当前的“扣掉最大输出后乘 80%”。[模型限额](/home/hdzk/YangS01/harness/codex/codex-rs/protocol/src/openai_models.rs:534)、[运行时判定](/home/hdzk/YangS01/harness/codex/codex-rs/core/src/session/context_window.rs:62)

## 建议用于本项目的方案

### 第一优先级：解除独立摘要预算的 2,048 瓶颈

增加明确的摘要策略配置，把模型能力上限、普通请求输出预算、摘要请求输出预算分别表达。若继续按 deepseek-harness 的默认值对齐，**摘要默认额度可以选 65,536**，实际请求必须同时受模型最大输出、摘要输入占用和上下文余量限制。输入选择也必须按新的输出额度重新计算；不能只替换常量，沿用按旧额度选择的输入。

生成额度只允许模型有足够空间完成推理和摘要，不要求生成同样长度的摘要。保留简洁的摘要指令，并同时校验：正常结束、可见文本非空、不含工具调用、符合现有 128 KiB 摘要文本限制、下一步投影确实缩减。额度提高后可能更容易撞到文本大小限制，因此这项验证也必须覆盖。若大跨度历史无法产生有用的小摘要，应缩小选区或分段摘要；不能把不完整摘要直接保存。

65,536 是可借鉴的默认上限，**不是已通过这次真实 GLM 请求验证的最小必需值，也不保证所有请求成功**。现有账本没有 reasoning token 细分，无法确认原来的 2,048 有多少用于推理。应先离线测试，再通过获授权的真实任务验证实际用量、耗时和摘要效果。无需根据模型名称盲目增加关闭思考等提供方专用参数。

### 第二优先级：改进输入投影和 token 计量

- 在 LLM 摘要前先做可追溯、无模型的工具结果整理。优先处理历史大附件列表、重复读取；保留资源 ID、作业状态、输出偏移和已发生副作用，完整原文继续保存在持久历史。不能简单忽略所有版本差异后认定两次读取等价，也不能把结构化工具结果任意截成无效 JSON。
- 当前分页仅影响新读取，已有两份合计约 92 KiB 的附件列表不会自动消失。需要对旧历史的模型可见投影单独处理。
- 优先使用与模型匹配的 tokenizer 或提供方计量；恢复会话时可以复用经过请求前缀、模型和工具定义校验的 usage 锚点，变更后失效。保留有边界的估算回退，不能把本次摘要的 84,179 输入 token 直接当成另一种执行请求的准确值。
- 审核普通执行预算与模型能力字段的关系。如果要允许每步输出预算低于能力上限，应显式配置并据实际值预留；不应为避免压缩就悄悄把用户配置的 256,000 改成 8,192。deepseek-harness 的普通输出默认也确实是 256,000。

### 第三优先级：按错误类型有界恢复

以下是本项目可选择增加的机制，不能描述为 Codex 或 deepseek-harness 已有的默认提额行为：

- 仅对明确的摘要输出耗尽，在预算确实可以增加时允许最多一次完整重生成；遵守总超时、费用准入、取消及租约校验。已到策略上限或上下文没有余量时，不能原样反复请求。分段摘要也需要显式总调用数与费用边界。
- 丢弃本次不完整摘要，不拼接成完整检查点；不重跑执行轮或任何已完成工具。当前摘要不执行工具、成功后 CAS 保存的边界继续保留，失败调用的用量照常结算。
- 输入超窗可使用有实际缩减证据的投影重建、较小摘要选区后再请求；传输失败使用自身的重试策略。三个错误类别不共享一个无限重试循环。
- 自动压缩失败后继续执行，可以参考 deepseek-harness，但仅在确认当前实际请求仍有足够上下文余量时采用；否则保持历史并返回可恢复错误。当前字节估算不足以单独证明这个条件。

## 修复时应验证的行为

1. 用这次捕获历史及本地模拟提供方，覆盖低预算 `length`、提高预算正常结束、仍被截断、取消、租约失效、模型上限小于策略额度、摘要大小超限与无缩减。
2. 失败保持原历史及版本；任何恢复不执行部分工具或重放已完成工具；每次摘要调用均记录实际预算和用量。
3. 计量锚点跨运行恢复可用，模型、工具或前缀变化会失效；裁剪不拆散工具调用组，不丢作业定位信息。
4. 获授权后使用真实模型恢复任务，验证“压缩正常完成并继续执行”，而不仅是接口返回 200；再评估成本与耗时。

上文源码研究与方案对照完成后，用户要求继续实施；实际实现、验证与部署记录如下。

## 实施与验证

用户随后要求按上述方案优化、通过真实任务验证后部署。实现已合入当前工作区并部署到 **23000**，版本 `harness-compaction-recovery-20261114t040048z`。

具体变更：

- 摘要输出首轮默认 `65,536`，第二次完整生成默认最多 `131,072`；配置使用 `MULTICA_NATIVE_COMPACTION_POLICY_JSON`，接受 `max_output_tokens` 与 `retry_max_output_tokens`。每次请求均受模型能力和剩余上下文限制。
- 空摘要和明确的输出上限耗尽共用一次恢复机会。仅在增大额度仍能装入上下文时，才以同一历史选区重生成完整摘要；网络、鉴权和其他提供方错误不触发该次恢复。两次调用共同受十分钟上限、配额准入、运行 claim 与 CAS 保存约束。
- 摘要需为非空文本、低于 128 KiB，并使下一步模型可见历史缩小；否则保留原检查点。持久历史不因摘要投影或失败而删除。
- 在历史投影中，对同一工具参数下精确重复的大型附件数组，只压缩早先重复的附件数组并标注后续完整结果引用；每个议题读取的 revision、status、timestamps 和其他字段保持原样，附件清单变化时仍完整保留。原始持久消息不变。
- 持久化纯文本请求的提供方用量测量和前缀字节数；只有模型部署、能力、工具定义、输出额度和已测前缀都完全匹配时，恢复后才可使用。图片/附件请求仍走保守估算；压缩后清除此锚点。

### 真实任务验收

在切生产前，于 managed development database 创建隔离的 Native run，使用失败任务 pinned `glm-5.3-flash` 部署快照和原任务 62 条消息运行真实模型。真实 summary 请求用量为 input `69,735`、output `21,990`，正常结束；之后三次执行调用均 HTTP 200。智能体读取隔离目录中带随机 nonce 的文件，回答包含原任务标识与 nonce，验证压缩后仍能继续读取并答复。验收核对原 62 条持久消息逐条不变、摘要已提交、工具组关闭、没有非只读工具调用。

隔离任务不持有原生产议题凭据；智能体尝试的 `multica_get_issue` 被权限边界拒绝，随后如实报告，未修改议题、创建评论、启动训练或委派成员。这说明本次真实验收证明的是摘要和运行续接路径，不是业务数据审阅或生产任务完成。原生产 task 与 session 没有被重试或写入。

### 检查与部署

- 定向摘要与 Handler 集成测试通过，包括 2,048 截断回放、65,536 默认额度、一次提高至 131,072、连续截断保留历史、模型额度阻止无效重试、摘要过大/不缩小拒绝、provider 请求拒绝不重试，以及慢摘要期间续租。
- agentstate、engine、LLM 包测试通过；daemon Native/silent 测试通过；相关 Go packages `go vet` 通过。
- 真实 provider acceptance 之后运行独立私有证据校验，通过并确认原历史未变。真实调用报表、checkpoint、凭据和浏览器截图只保存在被忽略的私有目录。
- 生产 API、Web 与 daemon 已切换到 `harness-compaction-recovery-20261114t040048z`。`/readyz`、browser 登录刷新与新模型表单默认值均通过；已保存模型配置和数据库迁移集合未变，13000 容器状态未变。备份、切换和回退记录位于 `.multica/harness-deploy/rollout-compaction-recovery-20261114t040048z/`，目录中含私有数据，不得提交。
- 本次没有在生产上重试真实任务，也没有对 GLM 的输出截断分支做真实复现；提额分支由确定性 provider 回归测试覆盖。真实模型验证覆盖了扩大后的默认额度和压缩后执行。
