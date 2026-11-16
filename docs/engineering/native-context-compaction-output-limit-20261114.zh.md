# Native 上下文摘要输出耗尽排查

2026-11-14；用户要求先排查原因。本次仅只读查询 23000，并在受管开发数据库和本地模拟模型中回放；没有修改实现、线上配置、任务状态或重试真实任务。

## 结论

任务 `01a1d7cd-0d8a-78ca-a89f-48d66323056a` 是 YANG-13 的数据与标注工程师运行。
它在执行普通模型步骤前进入历史压缩；摘要请求使用代码中的独立 **2,048 输出 token 上限**，生成到上限后以 `length` 结束。应用将摘要失败映射为 HTTP 502，返回 `model_output_limit_exceeded`。

模型配置里的 256,000 最大输出已经保存在该任务快照中，但摘要构造代码仍使用 `min(2048, caps.MaxOutputTokens)`。因此该配置只能进一步缩小摘要上限，不能把摘要预算提高到 2,048 以上。这个固定值在原 HEAD 中已存在；上次默认值与恢复优化没有覆盖摘要预算。

## 线上证据

时间均为北京时间，2026-11-14：

| 项目 | 实际值 |
| --- | --- |
| 任务开始 / 失败 | 10:05:03 / 10:06:00 |
| 模型 / 协议 | `glm-5.3-flash` / Chat Completions |
| 任务模型上下文 / 最大输出 | 512,000 / 256,000 |
| 此任务的模型调用数 | 1，purpose=`summary`；没有普通 execution 调用 |
| 上游 HTTP 状态 | 200 |
| 输入 / 输出 / 缓存 token | 84,179 / 2,048 / 0 |
| 结束原因 / 请求输出上限 | `length` / 2,048 |
| 调用耗时 | 57,000 ms |
| 账本 outcome | `failed` |
| daemon 收到的结果 | HTTP 502，`model_output_limit_exceeded` |

关键日志只包含安全诊断字段：

```text
native model summary failed
failure_code=model_output_limit_exceeded termination=length
max_output_tokens=2048
usage={InputTokens:84179 OutputTokens:2048 CachedTokens:0}
```

请求已通过平台准入并到达提供方，返回了明确终止原因及用量。现有账本没有保留 reasoning tokens 的细分，因此不能判断 2,048 中思考与可见摘要分别占多少。

## 为什么一启动就压缩

Engine 的阈值为：

```text
(context_tokens - max_output_tokens - 1024) × 80%
= (512000 - 256000 - 1024) × 80%
= 203980（整数计算）
```

该运行恢复同一议题的历史检查点：62 条消息，原始内容 223,439 字节，没有已有摘要，也没有待执行工具组。按实际 `Checkpoint.ModelMessages()` 投影重建请求后，**不含工具定义的请求就有 254,223 字节**。

新一轮 Engine 尚无本轮 provider usage 校准，先按请求字节保守估算；254,223 已超过 203,980，足以单独触发压缩。加入工具定义只会增加请求。压缩的内部请求约 269,275 字节，覆盖 61 条历史消息；它与 SDK 发送的封装字节数有少量差异。

隔离比较仅将输出预留改成 8,192 时，不含工具定义的估算为 254,221，阈值升为 402,227；这只说明大输出预留使压缩更早发生，不证明真实完整工具请求一定无需压缩，也不是降低输出预算的修复建议。

历史中还有两次旧版议题读取，每次包含 85 个附件元数据，合计 92,227 字节。两份结果在 `revision`、`updated_at`、`last_activity_at` 上不同，不满足“完全相同读取结果”的去重条件。新版分页作用于新的工具读取，原始持久历史仍然保留。

## 失败与历史保留

`compactNativeCheckpoint` 仅对空摘要重试一次；`length` 造成的输出耗尽不会自动重试。摘要生成成功且校验通过后才保存新摘要；错误返回发生在保存之前。Engine 收到压缩错误后结束当前运行。

开发数据库回放确认：HTTP 502 后原检查点版本、全部历史内容均不变，模型只调用一次。线上当前检查点版本为 89、消息 62 条、无摘要，运行已经失败并释放租约。

## 复现与验证

私有诊断目录：`.multica/harness-deploy/diagnosis-compaction-01a1d7cd/`，包含历史副本与仅用于诊断的 Go overlay；不得提交或输出其中历史内容。

通过 `make env-exec` 注入开发数据库，使用 HANDOFF.md 中的 Go 与缓存路径运行：

```text
go test -overlay=<诊断目录>/overlay.json ./internal/handler -run TestDiagnosisCompactionOutputBudgetReplay -count=1 -timeout=60s -v
```

实际输出：

```text
replayed summary request budget=2048, fixture terminal=length
POST /native/checkpoint/compact: expected 200, got 502:
{"code":"model_output_limit_exceeded","error":"native context compaction failed; original history is preserved"}
FAIL
```

- 完整历史回放与仅四条简单消息的最小回放均复现同一 502，说明构造出的摘要预算与错误处理路径不依赖特定业务内容。
- `overlay-preservation.json` 验证错误码、原始完整历史、原版本及无自动重试：通过。
- `overlay-trigger.json` 验证实际历史投影与触发阈值：通过。
- 仅在另一份 overlay 中将摘要上限改成 8,192，模拟模型在预算足够时正常结束，同一处理链通过。该实验验证预算传递与成功路径，不证明真实模型的 8,192 足够，也没有修改源文件或线上服务。

没有重跑完整代码测试或真实提供方请求。本次是诊断，线上问题仍需修复和实际任务验证。

## 后续修复方向

先调整摘要专用输出预算，并为输入大小、模型上下文与推理模型行为预留合理空间；有界处理明确的输出耗尽，继续保留原始历史和禁止执行部分工具调用的边界。同步检查普通执行的输出预留与压缩阈值，避免仅扩大模型最大输出就频繁进入压缩。

仅继续增大模型表单中的最大输出，无法解除摘要的 2,048 上限；直接重试同一配置也不改变这条限制。

代码定位：

- `server/pkg/agentstate/context.go`：`SummaryInput` 的独立摘要预算。
- `server/internal/daemon/engine/engine.go`、`context_budget.go`：输出预留、压缩阈值与新一轮估算。
- `server/internal/handler/native_context.go`：摘要错误映射、重试边界与保存顺序。
