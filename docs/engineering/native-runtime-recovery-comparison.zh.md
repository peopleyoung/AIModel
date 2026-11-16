# 智能体运行恢复机制对比

核对日期：2026-11-14。问题背景见 [Native Runtime 运行错误排查](native-runtime-errors-20261114.zh.md)。本次仅研究和记录，没有调用真实智能体或变更运行配置；由主智能体独立完成。

## 来源与适用范围

- Codex：本地 `/home/hdzk/YangS01/harness/codex`，HEAD `4e2dfd223`。官方 OpenAI 文档搜索/页面访问本次遇到网络不可达及 HTTP 403，因此以下实现结论依据本地源码快照，不宣称适用于所有已发布版本。
- deepseek-harness：本地 `/home/hdzk/YangS01/harness/deepseek-harness`，HEAD `f3803c9697`。以下行为取决于相应插件是否加载。
- Claude Code：[运行原理](https://code.claude.com/docs/en/how-claude-code-works)、[成本与用量管理](https://code.claude.com/docs/en/costs)，已获取正文。它是产品文档证据，不能用于推断未公开的内部恢复算法。
- Qoder：按 Qoder 中文版 CLI 理解 `qodercn`；本机也存在该入口。依据已读取的官方 CLI/SDK 文档，未核实本机安装版本是否具备文档中的全部能力。

下文将上下文容量、短期限流、账户额度及单次输出上限分开。压缩、等待和停止分别解决不同约束。

## Codex

1. **控制历史大小。** 采样前会检查即将进入上下文的新输入，在超过条件前运行压缩；工具输出写入模型历史时应用截断策略。
2. **按错误类型重试。** 暂时性限流、超时和流错误可按服务端重试时间或带抖动的指数退避重试；有重试预算。真正的 `QuotaExceeded`、`UsageLimitReached` 以及 `ResponseIncomplete` 不走普通重试路径。
3. **保留不完整响应的细节。** Responses 解析保留 `incomplete_details.reason`、response ID 和 usage。`max_output_tokens` 等不完整终态返回结构化错误；特定 `interrupted` 原因有单独处理，不能把全部 incomplete 当成同一种可续写响应。
4. **失败仍核算用量。** 不完整响应的 usage 计入花费，但不替换成功的上下文基准。网络/流恢复也包含状态和传输方式处理，不等于重跑整个用户任务。

源码定位（相对于上述 Codex checkout）：

- `codex-rs/core/src/session/turn.rs`：`run_pre_sampling_compact`、`run_sampling_request`。
- `codex-rs/core/src/context_manager/history.rs`：`record_item_with_metadata`、`truncate_function_output_payload`。
- `codex-rs/core/src/responses_retry.rs`：`handle_response_stream_error`，保留服务端 deadline，并输出重连状态。
- `codex-rs/protocol/src/error.rs`：`CodexErr::retry_delay`，明确列出可重试与终止错误。
- `codex-rs/codex-api/src/sse/responses.rs`：`response.incomplete` 分类。
- `codex-rs/core/src/session/mod.rs`：`record_incomplete_response_usage`。

## Claude Code

官方文档确认，接近上下文限制时自动将旧对话压缩成摘要，保留请求和关键代码片段；可以用 `/context` 查看占用，用 `/compact` 指定保留重点。摘要可能丢失细节，不能当作无损存储。如果单个巨大文件或工具结果导致压缩后立即再次填满，连续若干次后停止自动压缩并报错，避免循环。[来源](https://code.claude.com/docs/en/how-claude-code-works#when-context-fills-up)

官方成本文档说明，v2.1.234 及之后版本可在达到用量限制后等待重置并自动继续被中断任务；具体自动进入等待的条件和 `/rate-limit-options` 路径另有文档，管理员可用 `autoContinueAtUsageLimit` 管理该行为。已读取的成本页足以确认该能力存在，不能据此声称所有错误或旧版本都会自动等待。[来源](https://code.claude.com/docs/en/costs#when-a-developer-asks-about-a-limit)

文档同时说明，推理 token 按输出计费，预算可达数万 token。不能从其他产品的长回复推断它们使用与 Multica 相同的 8192 输出上限。此次未取得足以证明 Claude Code 对每一种输出截断都自动续写的材料。[来源](https://code.claude.com/docs/en/costs)

## deepseek-harness

1. **共享测量。** `token-meter` 在请求封装一致等条件满足时复用 provider usage，再计算历史变化；不满足条件时退回启发式估算。其约四字符/token 的启发式会低估 CJK 和 JSON Schema，不能作为精确配额 tokenizer 直接照搬。
2. **先裁剪再摘要。** `compaction-basic` 默认按窗口 80% 与输出/额外余量共同决定触发点；可选 pruner 先缩短巨大工具结果，重测后若已经足够小，就跳过模型摘要。原始结果保留在追加日志中，后续模型输入使用替代内容。
3. **压缩有边界。** 确认 `CONTEXT_WINDOW_EXCEEDED` 后默认最多做一次溢出恢复；摘要失败或无法缩小不能无限循环。pruner 只有达到压缩触发条件才运行，不会自动清理所有低于压力阈值的长历史。
4. **重试在持久步骤边界。** `llm-retry` 默认对 `EMPTY_RESPONSE`、`RATE_LIMIT`、`SERVER`、`TIMEOUT`、`TRANSPORT` 最多重试 5 次，退避从 500 ms 到 10 s，带 10% 抖动；符合策略边界的 `Retry-After` 优先。先记录 retry，再等待，再重建失败步骤，避免重跑已经完成的整个任务。
5. **输出耗尽停止。** agent-loop 持久记录该响应后，遇到 `max-tokens` 在调用工具执行器之前返回相应回合结束原因。Goal 驱动也停止自动续行；不能把它描述为无限自动补全。

存在无限 `always` 重试模式，但需显式配置，且每次请求仍可能计费。默认短退避也不保证能跨过一分钟限额窗口，Multica 需要提供实际的可重试时间。

来源（相对于上述 deepseek-harness checkout）：

- `packages/llm/token-meter/README.md`、`src/index.ts`。
- `packages/compaction/compaction-basic/README.md`、`src/index.ts`。
- `packages/compaction/compaction-tool-result-pruner/README.md`、`src/index.ts`。
- `packages/llm/llm-retry/README.md`、`src/index.ts`。
- `packages/llm/llm/src/retry-policy.ts`。
- `packages/core/agent-loop/src/agent.ts`：`finish.kind === 'max-tokens'` 在 `tools.execute` 前返回。
- `packages/goal/goal-round-driver/README.md`。

## Qoder / qodercn

官方文档确认：

- 接近上下文限制会自动压缩，也支持 `/context`、`/compact`；长任务可拆成不同会话。[来源](https://docs.qoder.com/cli/troubleshoot-performance)
- 主会话请求默认最多 **5 次总尝试**，即首次请求加最多 4 次重试。`general.retryFetchErrors=true` 默认对部分网络异常重试。[设置](https://docs.qoder.com/cli/settings-reference)、[错误排查](https://docs.qoder.com/cli/troubleshoot-faq)
- 排队码 `10605` 通常由 CLI 等待并重试；`500`、`10408`、`10500` 等暂时错误建议有界退避。每日用量 `110`、额度耗尽 `113` 等单独处理，不能原样立即重试。[错误码](https://docs.qoder.com/cli/sdk/errors)
- SDK 外层不自动重试，不能把 CLI 内部重试等同于 SDK 会自动重启失败会话。[来源](https://docs.qoder.com/cli/sdk/errors)
- 完整会话日志可用于继续/恢复。[来源](https://docs.qoder.com/cli/sessions)

配置中还公开了每工具的 `model.summarizeToolOutput` 预算，但该文档不能证明其内部裁剪算法。公开材料没有充分说明每种输出截断的自动恢复方式，本次不作推断。

## 四个模型参数的配置方式

以下为同日追加核对结果，区分产品配置、适配器默认值和供应方真实能力。

| 产品 | 上下文容量 | 单次输出上限 | 工具参数字节数 / 最大工具数 |
| --- | --- | --- | --- |
| Codex（本地源码） | 来自远程/内置模型目录；`model_context_window` 可覆盖，已知最大窗口会约束覆盖值；压缩阈值可另设 `model_auto_compact_token_limit`。 | 主对话 `ResponsesApiRequest` 没有 `max_output_tokens` 字段，该请求路径由服务端决定输出边界；不能套用 Multica 的固定 8192。 | 没有找到与 Multica 四项模型能力表对应的统一配置。`tool_output_token_limit` 控制返回结果的历史长度，不是调用参数大小。 |
| Claude Code | 由选定模型及上下文选项决定；本次未核实当前配置页的全部覆盖选项。 | 本机 2.1.314 安装包包含 `CLAUDE_CODE_MAX_OUTPUT_TOKENS` 及对应配置提示；默认数值未核实，不引用固定 32K/64K。 | 未核实到对等的公开统一设置。安装包存在工具并发控制变量，但并发数与工具种类数不同。 |
| deepseek-harness 的 DeepSeek Messages 适配器 | 内置两款模型目录为 1,048,576；未声明精确容量时 `defaultContextWindow` 默认 1,000,000。均为该源码快照的配置值。 | 适配器 `maxTokens` 默认 256,000；请求显式值优先，其次模型条目值，再次适配器值。发现目录也可能约束模型条目的输出值。 | 没有对应的统一 `max_tool_argument_bytes` / `max_tools` 设置；agent-loop 的 `maxParallelToolCalls` 默认 10，控制执行并发。 |
| Qoder CLI | 可用 `model.contextWindow` 显式覆盖；SDK 通过模型策略返回 `parameters.contextWindow`，可用模型元数据提供上下文配置。 | 由模型配置管理；已读取文档没有给出全模型共用默认数值或对等的顶层设置。 | 已读取文档未给出这两个对等统一数字；`tools.core` / `tools.exclude` 控制工具集合，不能解释为数量上限。 |

Codex 内置目录中，`gpt-6.1-sol` 的 `context_window=272000`、`max_context_window=872000`，默认压缩阈值由窗口的 90% 推导，另有有效窗口余量。远程模型目录和用户覆盖可改变结果；这些数字不能用于认证 Multica 所接网关的真实能力。来源：Codex checkout 的 `codex-rs/models-manager/models.json`、`src/model_info.rs`、`codex-rs/protocol/src/openai_models.rs`、`codex-rs/codex-api/src/common.rs`。

DeepSeek 数字来源：deepseek-harness checkout 的 `packages/llm/llm-deepseek/src/defaults.ts`、`models.ts`、`model-info.ts`、`serialize.ts`、`listed-catalog.ts`，以及 `packages/core/agent-loop/src/constants.ts`。它们属于特定适配器，不代表所有兼容 DeepSeek 的网关或其他适配器。

Qoder 来源：[配置参考](https://docs.qoder.com/cli/settings-reference)、[SDK 模型策略](https://docs.qoder.com/cli/sdk/model-policy)、[自定义模型](https://docs.qoder.com/cli/custom-models)。官方要求自带密钥模型通过 `/model` 的 Custom 向导配置；本文不建议手写凭据。

本次 OpenAI 官方配置页及 Claude Code 配置页访问返回 HTTP 403；没有把无法读取的网页或安装包中的字符串当成完整配置规范，也没有执行已安装的智能体 CLI。表中的“未核实”不代表没有内部限制。

## 对 Multica 的具体启示

1. **拆分准入拒绝原因。** 临时每分钟预算不足、并发繁忙、单请求永远超限与账户额度耗尽应分别返回安全原因和可恢复条件。临时不足可以等待 `retry_at`，单请求超限需要减少输入；统一 `quota exceeded` 无法正确指导恢复。
2. **在失败模型步骤上恢复。** 保留 checkpoint，展示等待状态，支持取消，并继续维护运行/会话租约。恢复不能重新执行已经确认的工具；工具结果未知时仍应停止。
3. **同时治理输入。** 85 个附件的完整元数据不应每次任务详情读取都反复增加约 46 KB。采用有界结果、分页或按需字段，再增加可恢复的历史裁剪。压缩阈值与每分钟配额是独立维度。
4. **统一经过验证的估算。** 使用匹配模型、路由与历史前缀的 provider usage 加增量和余量；缺少可靠数据时保守估算。不能简单复制四字符/token 或任意缩小系数。缓存命中也不会自动改变 Multica 现有 SQL 对 input token 的累计方式。
5. **对输出上限保留结构化终态。** 记录 finish/incomplete 原因、usage 与请求输出预算，区分预算耗尽和断流。依据已验证模型能力配置输出和推理预算；无论如何不能执行部分工具调用，也不能以无限重试掩盖相同请求持续截断。

这是恢复策略对比及改进建议；本次没有实现这些变更，也没有进行真实模型调用或生产恢复验收。
