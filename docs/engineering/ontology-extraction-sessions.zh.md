# 可恢复本体抽取会话：阶段性交付验收

任务：[03：运行可恢复的本体抽取会话](../../.scratch/business-ontology-training-squad/issues/03-durable-ontology-extraction.md)。检查日期：2026-12-02。

## 交付范围

本次提供材料快照上的持久抽取身份、构建批次、操作队列及租约，HTTP API 与任务级 MCP 共用授权和状态。提交重试绑定原 client token，超时后回查同一抽取身份；卡片答案绑定修订、输入摘要、理由和历史材料证据。每次读取、提交答案、恢复和后台派发重新检查工作区、任务及来源权限。取消请求只有在进程确认停止后才成为已取消。

受管 Nuwa 运行真实 B1 材料接收、B2 路由、B3 分词，以及 B4 机器过滤、语义判断和统一检查。未决卡片阻止 B4 完成；已接受的宿主答案重放到提议字段，不伪造人工签字。状态目录要求显式持久路径：`MULTICA_ONTOLOGY_STATE_DIR`，或 `MULTICA_WORKSPACES_ROOT/ontology-extractions`；服务端同时需要受管 `MULTICA_NUWA_DIR`。目录要求 0700 并拒绝符号链接，不回退到临时存储。

共享 Web/Desktop 页面提供材料选择、实际阶段、结构化回答、理由、证据、决定历史、取消及恢复，覆盖英文、简体中文、法文、日文和韩文。客户端使用 zod 与保守响应解析，等待状态定时查询；未知状态不会开放写操作。丢失提交响应后复用 token；更换卡片修订会清空旧回答草稿。页面明确说明任务卡可能把材料文本发送到配置的宿主模型。

## 未完成能力

尚无批准并验证的 embedding 适配器。B5 明确阻塞，B6 和持久 C1–C11 仍待执行；构建请求不能绕过未决判断。PDF/OCR 依赖没有安装，真实模型与真实客户材料外发未验收。任务 01 的独立合成探针仍能生成九文件收据，但这不代表持久抽取已经支持完整候选构建。任务 03 保持部分验收，不能据此关闭。

## 验证

- `UV_OFFLINE=1 make nuwa-runtime`：从固定归档和哈希依赖锁重建干净运行时。jieba 使用固定源码与固定 setuptools 构建后端，其余依赖要求 wheel；没有使用上游虚拟环境或安装器。
- Python 协议全套 9 个测试通过；将持久进程的工作目录与 Go 启动器对齐后，额外重跑 5 个持久协议测试通过。
- 全量 `pnpm typecheck --concurrency=2` 和 `pnpm lint --concurrency=2` 通过，lint 仅有已有警告。
- `VITEST_MAX_WORKERS=2 pnpm test --concurrency=1` 全部通过：core 177 文件 / 2298 测试，views 481 / 6009，desktop 60 / 668，web 35 / 279，docs 3 / 16，UI Lab 8 / 46，以及 Harness 与 Nuwa 协议套件。最后的窄屏修复另重跑共享页面与面板 8 个测试通过。
- Go 定向 `-race` 检查通过：8 个业务 HTTP 测试、3 个进程/目录测试、MCP 路由与 schema 测试、官方 Harness＋真实 Nuwa＋本地假 Responses 模型测试。HTTP 测试使用真实测试数据库；其中显式受管进程测试验证语义回答持久保存、旧修订拒绝、重复回答不重复计入、统一检查阻止构建，以及取消后保留决定历史。
- sqlc 使用本地缓存的固定 v1.31.1 成功重新生成；没有手改生成代码。`git diff --check` 通过。
- 浏览器以实际共享组件和模拟 HTTP 响应检查英文/简体中文、1280px/390px，展开决定历史，确认没有脚本错误或横向溢出，并检查截图。修复长来源摘要撑开回答表单的问题。此检查是隔离组件检查；本 checkout 的开发 API 端口由不匹配的进程占用，未进行完整应用 E2E，也没有停止该进程。

- 最后的 views 类型检查与面板 ESLint 检查通过。
- 受管环境中执行完整 Go 常规包 `-race` 检查。系统 Git 2.25.1 不支持 `git init -b`，导致 daemon、execenv、repocache 失败；直接使用已安装的 Git 2.50.1 及其 git-core 路径，三个包全量复跑均通过。WeCom 的 `TestRelayPublish_FenceHoldsAgainstThePublishingReplica` 首跑出现时序失败，单独复跑整个 WeCom 包通过。随后单独执行带 CLI 防护的 agent 全套 `-race`，通过；未执行用户安装的智能体 CLI。
- Go 全量仍不能报告全绿：真实测试数据库已有 13 张本分支迁移以外的历史表，`TestWorkspaceDeletionManifestCoversPublicSchema` 报未分类（`model_execution`、`model_execution_event` 及 11 张 `training_*` 表），与既有验收记录一致。本次新增 `ontology_extraction` 已登记且无缺失表。没有删除历史表或修改无关清理策略。其余常规包通过；与本次抽取相关的定向检查已独立通过。

## 双轴审查

由主智能体直接执行 `/code-review` 的规范与规格检查，基点为 `ab0a0b3cfc75ae63aa3df625bfc4cdc73bc70169`，审查该基点到本次暂存改动；遵从单智能体要求，没有创建或调度子智能体。

### Standards

对照根 AGENTS.md、组件契约和包边界检查。已修复 JSONB 改变嵌套答案键顺序导致相同回答重试被错误拒绝的问题：比较前解码并稳定序列化，保留数字精度；真实数据库回归先失败后通过。已修复进度页的窄屏表单溢出。状态在 Query 中，不新增业务 store；来源读取有权限检查；新增索引分别用单语句 CONCURRENTLY 迁移。当前没有遗留的本次规范缺陷。

### Spec

对照任务 03 及父规格的身份、恢复、任务卡、边界和共享页面要求检查。已修复缺失抽取 ID 的 MCP 查询可能落到创建路由的问题：非 submit 操作必须提供合法 ID，拒绝未知操作和身份覆盖参数；回归先失败后通过。保留 1 项未完成规格范围：批准的 embedding、OCR 和后续 B5–B6/C1–C11 持久构建能力尚未实现，按实际缺口展示并阻止误报完成；没有把合成探针作为完整交付证据。
