# Native 推理授权监控优化方案

日期：2026-11-16。本文记录 Native 摘要压缩请求被取消问题的诊断、修复和部署验收。原失败运行的具体取消来源仍无法从历史账本反推；修复已区分明确撤权与授权查询暂时不可用，并为后续事件记录可判别原因。

## 问题与影响

运行 `01a1e2f0-eb4b-79dd-a066-ec969c4ca095` 在 checkpoint 摘要压缩阶段失败，接口返回：

```text
native context compaction failed; original history is preserved
code=model_step_cancelled
```

已知摘要请求在启动约 2 秒后被取消，服务端没有取得 HTTP 响应或模型用量。同一智能体的其他摘要调用曾在相近时长后取消，也有成功完成的运行。服务端的 `watchNativeInference` 每 2 秒检查一次授权；任意授权检查错误都会取消上游模型请求。这个时序使 watcher 成为当前最强线索，但 `cancelled` 账本状态只表示调用上下文已取消，不能识别取消者。

影响是运行失败，而原 checkpoint 保留。用户手动重新执行会新建任务；Native session 通常按工作区、智能体和 issue/chat 范围复用，并不会因为手动 rerun 自动清空历史。因此，在取消原因未排除前反复重跑可能重复失败。

## 目标行为

- 授权被明确撤销时，尽快取消正在进行的模型请求。
- 授权查询遇到暂时性基础设施错误时，不把它误判为撤权；有限重查后仍无法确认则取消。
- 每次授权检查都能区分成功、明确拒绝和暂时不可用，并生成不含敏感数据的诊断原因。
- 响应返回 daemon 前和 checkpoint 写入前仍执行最终授权检查。
- 取消、超时或摘要失败不修改原历史；只有完整且有效的摘要通过版本 CAS 后才替换 checkpoint。

## 现有链路

1. `compactNativeCheckpoint` 创建最长十分钟的摘要请求，并用当前任务 claim、Native session 版本和 lease 建立授权检查条件。
2. `watchNativeInference` 每两秒调用 `authorizeNativeInference`；当前任何非 nil 错误都会触发 `cancel()`。
3. `authorizeNativeInference` 调用 `loadNativeInferenceRun`，当前后者将多种数据库查询错误统一折叠为普通错误。授权明确不匹配与数据库暂时不可用没有稳定区分。
4. `llm.Client.Complete` 收到 context cancel 后归类为 `model_step_cancelled`。摘要接口在摘要完整生成、校验并通过 checkpoint CAS 前不会改写历史。

主要代码：

- [授权加载与检查](../../server/internal/handler/native_inference.go)
- [推理 watcher](../../server/internal/handler/native_inference.go)
- [摘要及 checkpoint 提交](../../server/internal/handler/native_context.go)
- [Native checkpoint 获取与 lease](../../server/internal/handler/native_session.go)
- [checkpoint 获取 SQL](../../server/pkg/db/queries/native_session.sql)

## 修复设计

### 1. 为授权检查定义明确结果

将当前普通 `error` 结果改为内部可区分的授权结果，至少包括：

| 结果 | 例子 | Watcher 行为 |
| --- | --- | --- |
| `authorized` | 凭据、任务 claim、runtime、membership、scope、session 和 lease 均匹配 | 清零暂时错误计数，继续等待下一轮 |
| `denied` | 凭据不存在/已过期、任务非 running、attempt 或 dispatch 不匹配、runtime 不再归属该 daemon、membership 已撤销、session/lease/version 不匹配 | 立即取消上游请求 |
| `unavailable` | 数据库连接失败、查询超时、数据库暂时不可用 | 记录稳定原因码并有限重查；达到上限后取消 |

数据库 `ErrNoRows` 只有在该查询按契约表达“不存在即无权”时才归入 `denied`。其他数据库错误保留为 `unavailable`。任务、runtime、agent、workspace 等多步检查都应执行同样分类，不可把所有查询错误压成“授权失败”。客户端响应继续使用现有稳定错误，不返回数据库错误文本或内部身份信息。

### 2. 将暂时重查限制在 watcher

授权 watcher 维持两秒检查间隔。建议最多容忍连续两次 `unavailable`；第三次仍不可用则取消请求并记录 `authorization_check_unavailable`。任一次成功授权会重置连续失败计数，明确 `denied` 不经过重试立即取消。

父请求 context 被调用方取消或达到十分钟期限时，停止 watcher 并记录相应的本地原因。不能因为 `ctx.Err()` 后数据库查询失败而把它记录成授权撤销。

有限容错只延迟“暂时不能确认授权”的取消，不改变模型响应的最终使用规则：推理返回 daemon 前仍需授权检查；摘要保存前仍需验证任务 claim，并由数据库 session lease/version CAS 拒绝过期写入。授权无法确认时，不发送可执行结果、不提交摘要。

### 3. 记录最少但可判别的诊断

在 watcher 决策处记录固定枚举，不记录提示词、模型响应、daemon token、数据库 DSN 或原始 SQL 错误：

- `authorization_revoked`
- `authorization_check_unavailable`
- `request_context_cancelled`
- `request_deadline_exceeded`
- `authorization_restored`

可附带检查阶段（credential、task_claim、runtime、membership、scope、session_lease）、连续失败次数、请求 purpose（execution/summary）及耗时。日志应遵守现有 task/session 日志关联方式，并避免暴露工作区外信息。

### 4. 保持失败历史与副作用边界

- 被取消的模型响应整体丢弃，不把部分摘要或部分工具调用写入 checkpoint。
- 原 checkpoint 及其工具结果保留；不得为避免重复错误而自动清空历史或重放工具。
- 手动 rerun 继续创建新的任务记录，并按现有 Native scope/session 规则获取历史；本优化不改变手动 rerun 的任务语义。
- 不在此处增加摘要调用的通用自动重试。授权取消、上游断流、输出耗尽分别按原因处理，避免把非幂等模型步骤或部分结果混成一种重试。

## 实施步骤

1. **增加授权结果分类**：在 `native_inference.go` 内把明确拒绝与可恢复查询错误分开；保留 HTTP handler 对外的稳定、无敏感信息错误。
2. **更新 watcher**：仅对明确拒绝立即取消；暂时查询错误按有限连续次数等待下一轮，父 context 的取消/超时单独分类。
3. **补齐原因日志**：在 watcher 决策与摘要失败日志中关联固定原因码、检查阶段和 purpose。
4. **加入确定性回归测试**：抽出可注入授权检查的内部 watcher seam，覆盖授权短暂故障后恢复、持续故障达到上限、明确撤权立即取消及父 context 取消。避免通过关闭测试数据库来制造不稳定的集成故障。
5. **运行后端验证**：先运行相关 handler 测试和 Native compaction 测试，再运行 `go test` 涉及的 handler/daemon/taskfailure 套件与 `go vet`。测试不得解析或调用用户安装的 agent CLI。
6. **部署验证**：先在隔离候选环境用真实失败运行的 checkpoint 调用正式摘要接口，核对原因码、model call outcome 和 checkpoint version；部署后检查 API readiness、daemon 在线及生产任务/session lease。只有确认完整任务的业务工具不会重复产生外部副作用后，才可对生产失败运行发起一次手动 rerun；不可批量重试。

## 回归测试矩阵

| 场景 | 预期 |
| --- | --- |
| 第一次 watcher 检查暂时失败，下一次授权成功，摘要持续超过两个轮询周期 | 上游请求不被首次查询故障取消；摘要成功后正常 CAS 保存 |
| 连续三次检查暂时失败 | watcher 取消上游；日志原因是 `authorization_check_unavailable`；checkpoint 和 version 不变 |
| 凭据撤销 | 下一次检查立即取消；日志原因是 `authorization_revoked` |
| task attempt、dispatch 或 status 改变 | 立即取消；不得返回模型 response 或执行工具 |
| Native lease/version 不匹配或 lease 过期 | 立即取消；checkpoint 不变 |
| 父 context 主动取消 | 停止检查并报告 `request_context_cancelled`，不误记为授权撤销 |
| 父 context 到期 | 请求因总期限结束；报告 `request_deadline_exceeded` |
| 正常慢摘要 | watcher 反复授权成功；摘要能完成。沿用现有 26 秒慢摘要测试 |
| 普通 Native 推理 | 授权错误类别变化不改变协议响应、结果边界和工具安全行为 |

## 验收与恢复标准

代码验收需满足：

- 明确撤权仍然迅速停止付费模型调用。
- 单次或短暂授权查询故障不再直接造成 `model_step_cancelled`。
- 持续数据库不可用会在有限时间内停止请求，且不产生模型结果或 checkpoint 写入。
- 摘要正常跨过多个两秒轮询周期，失败也不会破坏原 checkpoint。
- 诊断能区分授权撤销、授权查询不可用、父 context 取消和 deadline。

部署验收需满足：

- 生产 readiness、Native daemon 心跳和任务 claim 状态正常。
- 隔离副本中的真实摘要调用成功并原子推进副本 checkpoint；生产原运行保持失败记录。生产 rerun 需先确认标注批次等外部副作用不会重复，本轮不要求为摘要验收触发完整业务任务。
- 若摘要成功，摘要替换只在完整摘要通过校验和 CAS 后发生；允许新任务输入先按现有流程追加，原始历史与工具结果必须仍可验证。
- 若仍失败，根据新原因码继续分流：授权撤销修复 claim/lease 状态；持续查询不可用修复数据库/服务健康；上游断流或输出上限进入独立模型恢复路径。

## 当前状态与限制

- **修复已完成并部署**：授权查询错误现分为 `denied` 与 `unavailable`。明确拒绝立即停止模型请求；暂时不可用最多连续容忍两轮，第三次仍失败时停止。成功授权会清零连续错误计数。响应返回前仍重新授权，摘要提交继续依赖 checkpoint lease/version CAS。
- watcher 记录固定原因码、检查阶段、用途和连续失败次数；父 context 取消及 deadline 与授权撤销分别记录。没有记录提示词、响应正文、daemon token 或原始数据库错误。
- 回归检查通过：`go vet ./internal/handler ./internal/daemon/engine ./pkg/llm ./pkg/agentstate`；`go test -race ./internal/handler -run 'TestNativeInferenceWatch|TestNativeContextCompaction' -count=1`。测试覆盖短暂错误后恢复、连续错误上限、立即撤权、父 context 结束和慢摘要。
- 候选版本使用生产数据库快照，在独立 API/数据库环境对真实失败运行 `01a1e350-428f-7238-8701-114e40bf5ad5` 的 33 条 checkpoint 历史调用正式 `checkpoint/compact` 路由。真实模型摘要 HTTP 200，耗时 59.16 秒，输入/输出 56,301 / 887 token，checkpoint version 从 60 原子推进到 61；摘要跨过多个两秒授权轮询周期。候选调用只修改副本，没有运行原任务工具。
- 生产部署版本为 `harness-native-watch-20261116t084139z`。`/readyz`、四个实例容器、Native daemon 新版本在线、620 条迁移集合、保存的模型配置和其他 72 个容器均通过核验；没有生产迁移。发布及候选验收证据位于 `.multica/harness-deploy/rollout-native-watch-20261116t084139z/`。
- 生产原运行仍保留 `failed` 状态、attempt 1 和 checkpoint version 58；没有对该生产运行创建新重试或触发其业务工具。此次候选真实摘要证明慢摘要能完成，但不能证明原始两秒取消一定由暂时性授权查询故障引起。后续若再出现取消，按 `cancel_reason`、`authorization_stage` 和 model call ledger 继续定位。

## 参考

- [Native 摘要实现](../../server/internal/handler/native_context.go)
- [Native 推理授权与 watcher](../../server/internal/handler/native_inference.go)
- [Native 慢摘要与撤权测试](../../server/internal/handler/native_context_test.go)
- [Native 推理撤权测试](../../server/internal/handler/native_inference_test.go)
- [Codex、deepseek-harness 与 QoderCN 恢复机制对比](native-runtime-recovery-comparison.zh.md)
