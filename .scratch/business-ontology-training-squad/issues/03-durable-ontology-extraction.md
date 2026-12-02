# 03: 运行可恢复的本体抽取会话

**What to build:** 用户基于材料快照发起持久抽取，查看阶段、回答澄清任务卡并保留理由，长时间解析或构建可查询、取消和恢复，工具超时不会丢失工作。

**Blocked by:** 01：验证 Nuwa 在平台内完成一次最小本体抽取；02：登记可追溯、可授权的抽取材料。

**Status:** ready-for-agent

**Delivery:** 2026-12-02，按用户确认的文本快照范围实现完成；实现与验证见 `08acc97cb` 及此前续作。`Status` 保留分诊含义，完成结论以本字段及末尾范围更新为准。

**Current scope:** 已登记文本快照的 B1–B6 准备与 C1–C11 构建。PDF/二进制导入与 OCR 移至[暂缓任务 26](26-deferred-pdf-ocr-intake.md)。

**Spec coverage:** 父规格《共享业务本体驱动训练小队全流程：功能规格》的 User Stories 07、08、10、11、79、80、81、82、85、86、87、88。

- [x] 抽取具有独立持久身份，关联材料快照、引擎、元模型和构建批次；准备 B1–B6 与构建 C1–C11 按实际引擎协议呈现进度和待处理事项，不虚构已完成阶段。
- [x] 文本快照的准备、向量化和构建采用提交、查询、取消和恢复契约，短时 MCP 返回可继续查询的身份；超时、重复通知或服务重启后定位原作业，不盲目创建新作业。
- [x] 宿主智能体能领取语义任务卡并提交结构化答案、理由及证据；缺失或冲突材料形成明确澄清项，人员可在共享界面参与澄清并查看记录。
- [x] 答案绑定卡片修订与输入摘要；输入变化后旧答案被拒绝，重试不重复计入决定，失败或未决事项不能被后续构建静默跳过。
- [x] 取消请求与已经停止分别展示；外部状态不明时先回查，无法安全恢复或缺少模型、embedding 能力时显示实际前提和人工处置入口。
- [x] 工作区、任务身份、来源权限和受管输入输出边界在每次读取和回填时校验；凭据脱敏，受限材料不随普通任务结果扩散。
- [x] Web 与 Desktop 共享进度、澄清、失败和恢复交互并支持已有语言；响应经 schema 保守解析。通过业务 HTTP API、真实测试数据库及外部模型或进程替身验证超时恢复、取消、过期回答、重复提交和越权；MCP 测试验证身份、schema 及可达性。

## Comments

### Implementation progress

- Added the persisted extraction identity, build identity, material snapshot digest, operation queue/lease, scoped source rechecks, structured decisions, retry handling, cancellation, and shared web/desktop progress and clarification UI.
- The managed worker persists its engine workspace and reports only engine-observed stages. The hash-locked runtime now includes source-built jieba and its pinned build backend. Real B1–B3 complete; B4 runs machine filtering, semantic cards and the unified check. B4 stays blocked until its cards settle. Host answers update proposal fields without forging human signatures. With an operator-configured durable semantic embedding gateway, real B5 matrix/diagnostics and B6 clustering run from validated, privately persisted receipts. A nonempty noun pool without a gateway blocks at B5. C1–C11 remain pending. No candidate completion is claimed.
- Go HTTP integration tests use the real test database for persisted submission/retry, immutable source identity, task and material scope, cancellation/resume races, lost-response recovery and nested JSONB answer retries. An opt-in managed-process test exercises semantic answers and the remaining unified card. MCP tests cover trusted identity, tool routing and rejection of commands without the required extraction identity. Python protocol tests cover real preparation stages, semantic-to-unified review, stale cards, immutable inputs, terminal cancellation and replay after an uncertain call.
- Shared Web/Desktop controls show progress, structured answers, reasons, exact historical evidence and recorded decisions in all five supported languages. Submission retries keep the original client token. Server configuration requires an explicit persistent state root; there is no temporary-state fallback.
- Acceptance remains partial: the durable gateway adapter and real B5–B6 are implemented and verified with a local HTTP service substitute. An operator must provide the documented durable semantic gateway; no real provider or customer-data egress was tested. Durable C1–C11 candidate construction is not implemented; PDF/OCR is not installed. Those capabilities must be added and verified before this ticket can close. The existing synthetic probe is not evidence of a durable full build.

- Verification and the two-axis review are recorded in [the acceptance report](../../../docs/engineering/ontology-extraction-sessions.zh.md). Frontend checks and focused real-database/managed-runtime checks pass; full Go verification retains the pre-existing 13-table workspace deletion manifest mismatch.

- Continuation on 2026-12-02 adds an immutable external embedding job identity, model revision and gateway binding; GET-before-PUT recovery, cancellation tombstones, receipt/index/vector limits, redacted failures and server-owned credentials. A real-database HTTP acceptance test runs the real managed process against a local durable gateway substitute, drops the first accepted submission response, reconstructs the process, rejects a model-revision switch, and verifies same-job recovery plus cancellation confirmation. Public metadata and the five-locale shared UI show the saved embedding job and disclose term egress. Final continuation checks are recorded in the acceptance report.

- Further continuation on 2026-12-02 adds durable native C1–C11 construction. Each stage exposes semantic questions followed by a digest-bound member review of corrected native ledger rows and explicit resolutions for manual gaps. Trusted member decisions are journaled before native writes and replayed after interruption; task credentials cannot sign, and queued member answers recheck membership/source access. The shared five-language panel requires explicit confirmation of the current answer and shows the nine candidate files and SHA-256 values. C11 verifies native references and rejects before saving the candidate receipt; publication, G0 and implementation execution remain disabled.
- Real isolated-process acceptance drives all 17 native stages with fixed synthetic text, deterministic semantic answers and human correction fixtures, then verifies nine artifacts and exact recovery. Additional regressions cover malformed rows, nonexistent anchors, stale/agent answers, rejection replay, interrupted native writes, cancellation during construction and artifact tampering. Real-database HTTP acceptance now continues through C1 member confirmation and cancellation, and checks reviewer revocation before dispatch. These are substitute-service/process tests, not real-provider or production acceptance.
- Ticket 03 remains partial and `ready-for-agent`: PDF/binary source registration, managed OCR jobs, OCR prerequisites/recovery UI and their integration tests still need implementation. The current source contract accepts text snapshots only. Do not close this ticket or treat its remaining dependency as satisfied by the text-construction acceptance. Full verification and the Standards/Spec review are recorded in the acceptance report.

### 2026-12-02：用户确认暂缓 PDF/OCR，文本范围实现完成

- 用户明确要求“暂时不做PDF和OCR”。据此收窄本票当前验收范围，PDF/二进制材料导入、受管 OCR、对应前提与取消恢复及集成验证转入[任务 26](26-deferred-pdf-ocr-intake.md)，暂不排期；不是把这些能力声明为已实现。
- `08acc97cb` 及此前续作已完成文本快照上的持久 B1–B6/C1–C11、语义任务卡与成员确认、原作业恢复、取消及九文件候选。本票七项验收按修订范围均已满足；证据和检查限制见[验收报告](../../../docs/engineering/ontology-extraction-sessions.zh.md)。
- 本更新取代上文因 PDF/OCR 未完成而维持部分验收及阻塞后续的结论；[任务 04](04-evidence-backed-candidate-review.md) 的文本范围前置依赖已满足，其候选审阅本身仍待实现。文本来源不提供平台已验证的 PDF 原件、页码、版面或 OCR 质量证据。
- 运行仍需管理员配置持久语义向量网关和宿主模型；真实服务集成、真实人员业务质量、客户材料外发及生产启用未验收。步骤确认不替代候选审阅或 G0，后续发布、绑定及业务执行仍须各自实现和授权。
