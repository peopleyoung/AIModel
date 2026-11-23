# Native 模型默认值与运行恢复

2026-11-14 已按用户指示部署到 23000，版本 `harness-runtime-recovery-20261114t013653z`。后端、前端和 Native daemon 同步更新；已有工作区模型记录保持原配置，没有启动真实智能体任务。

## 默认值

新建工作区模型时，上下文默认 **1,000,000 tokens**，最大输出默认
**256,000 tokens**。数值来自相邻 `deepseek-harness` 的
`packages/llm/llm-deepseek/src/defaults.ts`，核对版本 `f3803c9697`。
内置具体 DeepSeek 模型的 1,048,576 上下文规格与该通用默认值不同。
默认表单值并不验证上游能力，仍需按实际部署设置并测试模型。

工具参数默认上限仍为 **65,536 字节**，最大工具定义数仍为 **128**。
参考项目没有这两个字段可直接对照的统一默认值；其并行工具执行数 10
控制执行并发，不能拿来替换工具定义数。已有模型保留保存的显式配置。

## 配额等待

2026-11-17 更新已部署到 23000，版本 `harness-token-budgets-20261117t060001z`：
全局和工作区每分钟 token 预算默认关闭。
`MULTICA_LLM_LIMITS_JSON` 的 `global_tokens_per_minute`、
`workspace_tokens_per_minute` 可分别设为 `0` 关闭，正整数启用；留空或省略
对应字段也默认关闭，已有显式正数继续生效。并发默认 16/4、每分钟请求默认
600/60，用量预留、结算及同一运行的互斥继续执行。模型上下文、最大输出、
工具参数及工具数量上限仍有效；无需迁移或改写模型配置。其他部署需要
发布新版后端才能生效。以下等待策略仍用于并发、请求频率和已启用的
token 预算。

14:24 服务验收：四个容器健康、Native 在线且版本一致，原账号登录和任务/
运行读取均成功。编译默认值探针及部署二进制哈希核对通过；数据库、附件、
旧环境与 daemon 已备份。迁移集合、模型配置及任务状态未变，13000 和其他
55 个运行容器未重启；独立作业服务与隧道未更换。本次没有调用真实模型或
重跑业务。证据位于忽略目录
`.multica/harness-deploy/rollout-token-budgets-20261117t060001z/`。

共享准入区分三种拒绝：并发占满、滚动分钟请求/token 配额不足、单次预留
已经超过完整分钟限额。前两种在 HTTP 请求发送到模型提供方之前等待，
并发每 2 秒重新检查，分钟限额等一个完整的 60 秒窗口后重新检查。
每次 HTTP 尝试的准入等待预算最多 2 分钟，遵守更早的请求取消/截止时间。
SDK 的通用重试不会重新启动已经耗尽的准入等待。真正发到上游的 HTTP
错误仍保留原有 SDK 重试与逐次记账策略；已打开的生成流不会自动重放。

等待保留同一请求及已提交的工具结果，不回退或重跑工具。Native 既有的
租约续期和服务端授权监控持续工作；执行流使用原有 display-only 文本事件
显示等待，不增加旧 daemon 无法解码的协议字段。

单次预留超过分钟限额时立即返回 `model_request_exceeds_quota`，提示调整
历史、输出预算或配额。等待耗尽为 `model_quota_exceeded`。11 月 17 日更新
只改变 token 预算的默认启用方式，保守的文本字节估算方式保持不变；显式
启用预算时，等待不会使本来装不下的请求获得放行。

## 附件分页与重复读取

`multica_get_issue` 默认仅返回前 20 个附件，可设置 `attachment_limit` 为
1–30，并将返回的 `next_attachment_offset` 传给 `attachment_offset`。
每页保留议题当前内容、revision、附件 ID 及 `attachment_count` 总数。
分页只改变 Native 工具投影，普通议题 API 的响应契约不变。每次读取都会
重新访问授权 API，不能以缓存代替最新 revision。附件清单发生变化时应
从第一页重新读取；偏移分页不提供跨请求快照。

模型历史与摘要输入对至少 4 KiB、工具名/参数/结果完全相同的议题与评论
读取结果去重，只保留最新完整结果。旧结果处留下最新工具结果 ID 和摘要
哈希；变化的结果、工具调用与结果配对、写入收据及完整持久历史保留。
服务端同时验证投影历史和已安装 daemon 使用的原始完整历史，仍拒绝
任意修改过的输入。

## 结束原因和用量

Chat Completions 的 `length` 和 Responses 的 `max_output_tokens` 归为
`model_output_limit_exceeded`；流缺少终态归为 `model_stream_interrupted`；
上游失败仍有独立错误码。任何失败返回都不携带可执行的部分工具调用。

执行及摘要失败日志保留允许列表中的终止原因、此次请求的最大输出预算及
已报告的 input/output/cached tokens。原始 provider 错误文本不写入日志或
传给 daemon。Responses 的 incomplete/failed 和 Chat 的截断事件报告的
usage 仍用于结算；未报告的 usage 保持未知，不伪造为零。缺少正常终态的
流及明确失败终态在调用账本中标记失败。

## 验证

- LLM 协议、准入等待、取消、等待上限、SDK 重试边界、截断用量与工具安全回归。
- 检查点投影去重、完整历史保留、授权输入验证及已有恢复用例。
- Engine 完成写入 → 下一步准入等待 → 继续完成，确认只执行一次写入。
- 85 个附件通过 5 页全部取回；非法分页参数不发送到业务 API。
- 管理开发数据库中的跨副本准入及分钟窗口过期回归。
- 模型设置组件测试、相关前端类型检查/ESLint、相关 Go vet。

上述检查全部通过，模型设置组件测试为 9/9。实际检查入口：

```bash
# Go 使用 HANDOFF.md 中的受管 Go 与缓存路径
# 在 server/ 下：
go test ./pkg/llm ./pkg/agentstate ./internal/modelcontrol ./internal/daemon/engine -count=1
go test ./internal/daemon -run 'TestNative|TestSilent' -count=1 -timeout=90s
go vet ./pkg/llm ./pkg/agentstate ./internal/modelcontrol ./internal/daemon/engine ./internal/daemon ./internal/handler
# 通过 make env-exec 注入开发数据库后，在 server/ 下：
go test ./internal/handler -run 'TestModelControl|TestNative(Inference|ContextCompaction|ExecutionHTTP|BusinessTools)' -count=1 -timeout=120s -v
# 在仓库根目录：
pnpm --filter @multica/views test settings/components/models-tab.test.tsx
pnpm --filter @multica/views typecheck
pnpm --filter @multica/views exec eslint settings/components/models-tab.tsx settings/components/models-tab.test.tsx
git diff --check
```

没有运行完整仓库测试、完整前端测试或真实模型验收。部署前确认没有活跃平台任务、模型调用、会话租约或远程 namespace 作业；数据库、附件、旧二进制及部署环境已备份并校验。

23000 部署后四个容器健康，后端、前端和 Native runtime 版本一致。实际 Chromium 登录和刷新通过，新建模型表单值为 1,000,000 / 256,000 / 65,536 / 128；只检查草稿，没有保存或调用提供方。已有模型配置及数据库迁移集合未变。13000 四个容器的 ID、启动时间和重启次数未变，登录页正常；独立作业服务与隧道保持原进程。

发布证据在私有目录 `.multica/harness-deploy/rollout-runtime-recovery-20261114t013653z/`。YANG-13 未重新运行，本轮部署检查不构成真实任务恢复或训练业务验收。
