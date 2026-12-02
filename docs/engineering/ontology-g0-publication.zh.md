# G0 审核与不可变本体发布

任务：[05：通过 G0 发布不可变本体版本](../../.scratch/business-ontology-training-squad/issues/05-g0-immutable-ontology-publication.md)。

本次只交付固定文本来源的本体审核与发布。PDF/OCR 仍按用户决定暂缓；岗位绑定、真实连接器及 G1–G5 的具体业务流程由后续任务实现。本次不改已有智能体、不启动训练或生产操作。

## 审核和发布契约

- 工作区 owner/admin 可以分别配置 G0–G5 的人员。同一人员可以兼任。配置修订追加保存，并检查预期修订；普通成员及任务、智能体凭据不能修改配置。指派不授予材料权限。
- `stage_review` 固定业务主体、检查点、动作、内容摘要、本体与连接器版本、目标状态、范围、配置修订、申请人、唯一操作身份和过期时间。G0 的连接器列表明确为空，不能据此取得业务执行能力。
- 申请固定确切候选、上一个发布版本、语义/行为差异、来源文本快照、引擎、元模型及消费契约。候选必须是最新已保存、无阻断问题的修订。引擎 manifest、导入收据及聊天文本不能代替认证人员的审核。
- `stage_review_event` 追加 pending、approved、returned、rejected、revoked、expired、invalidated 记录，区分人工结论与系统失效。人工身份取自已认证请求，不接受客户端指定签名人。没有能够检查来源的合格审核人时明确等待。
- 每项申请及其批准在申请后 30 天过期；界面显示确切截止时间。过期、撤销或失效不会删除历史。使用同一仍有效的固定版本不重新执行 G0；内容修订或失效后需要新审核。
- 批准和版本插入处于同一事务。工作区锁串行化审核与配置，抽取行锁和来源行锁防止候选/权限并发变化。决定校验摘要、预期事件序号、当前资格、当前来源证据及唯一请求身份。同一请求重试不会重复发布；其他并发批准不能复用旧结论。
- `ontology_publication` 仅插入，不提供更新、删除或覆盖接口。后续候选形成新版本，旧内容、来源快照和版本依据保持不变。候选 DTO 的 G0、发布、执行标志仍为 false，实际批准权威位于审核记录及发布服务。
- 本体库向工作区成员共享定义，独立于抽取/原始材料可见性。公开版本不返回来源正文、澄清答案或审阅笔记；原材料仍走材料 API 的现行权限检查。来源快照在审核/发布证据中私下固定；公开引用包含材料、修订及 SHA-256。
- 发布只保存、校验和展示声明，不运行包内代码。规则指导、未实现行为、事件和流程仍按候选能力边界展示。

## 后续关卡的复用边界

`server/internal/service/stage_review.go` 集中管理检查点责任、追加式结论、幂等重试、过期、撤权及确切执行意图验证。后续关卡应由各业务服务固定其证据并复用这些语义，不能另复制状态机或相信 UI/引擎布尔值。

`StageReviewService.RequireApproval` 接受由可信业务服务构造的确切主体、动作、摘要、本体/连接器版本、目标及范围，复核人员资格和批准状态。调用者须在事务中持有工作区锁，并核验该业务主体的实时证据。

`OntologyPublicationService.RequirePublished` 是固定版本的消费入口：验证当前成员、指定工作区/版本/摘要、原审核人员及来源权限和哈希，不要求版本仍是最新候选。消费服务仍须独立验证业务数据、工具、凭据和自身操作权限。任务 06 负责把它接入已有智能体的岗位绑定。

## HTTP 与界面

工作区前缀 `/api/workspaces/{id}`：

| 接口 | 用途 |
| --- | --- |
| `GET /stage-review-policies` | G0–G5 当前责任及可管理提示 |
| `PUT /stage-review-policies/{checkpoint}` | 管理员按预期修订保存审核人 |
| `GET /ontology/publications` | 独立于原始材料权限的已发布定义库 |
| `POST /ontology/extractions/{extractionId}/publication-reviews` | 固定确切候选和发布差异，申请 G0 |
| `GET /ontology/extractions/{extractionId}/publication-reviews` | 分页查看审核及全部结论历史 |
| `POST /ontology/extractions/{extractionId}/publication-reviews/{reviewId}/decision` | 明确确认后通过并发布、退回、拒绝或撤销 |
| `GET /ontology/extractions/{extractionId}/versions` | 分页固定版本摘要 |
| `GET /ontology/extractions/{extractionId}/versions/{version}` | 固定文件、定义、版本依据和相对此前发布版本的差异 |

审核历史使用时间及 ID 的复合游标，避免时间相同的记录被遗漏。版本列表和本体库省略完整文件及差异，详情按固定版本读取。

所有新增响应通过 core 的 zod/`parseWithFallback` 边界转换，并检查工作区、主体及版本身份。缺失权限、未知状态、事件状态不一致或未知消费契约均不能启用确认或使用。

Web/Desktop 沿用已有本体材料入口，挂载同一共享组件，包含 G0–G5 责任配置、确切候选差异、能力边界、确认理由、显式复选框、结论历史和版本库。未保存/历史候选不能批准；失败保留理由、选择及重试身份。en、zh-Hans、fr、ja、ko 均提供文案和可访问的操作名称。

## 验证记录（2026-12-02）

### 已通过

- 业务 HTTP + 真实受管数据库的 `TestOntologyPublication*`，使用测试引擎边界及隔离材料/工作区。覆盖不可变版本、第二次发布和差异、G0–G5 配置、无审核人、来源权限不足、普通成员/任务凭据拒绝、当前人员撤销、跨工作区、摘要/校验阻断、退回/拒绝/撤销/过期/修改失效、重复/并发批准、同时间戳历史分页及来源与定义分离。
- `go test -race ./internal/handler ./cmd/server ./internal/service -run '^(TestOntologyPublication|TestOntologyCandidate)' -count=1` 通过。补充人员移除与摘要列表后，`go test -race ./internal/handler -run '^TestOntologyPublication' -count=1` 再次通过。
- 实际 router/auth middleware 测试从已登记文本、明确构建夹具和候选修订走到 G0、版本及本体库，确认签名人是认证用户。夹具的 manifest 标识显式替换成该测试抽取的真实 ID，不伪称原生构建验收。
- Core 最终两个候选/发布契约测试文件共 19 项；Views 最终五个本体组件测试文件共 35 项。包含未知状态/权限保守处理、身份错配、确切内容确认、错误保留草稿、只读管理及五种语言的审核控件。
- 全仓 `pnpm typecheck`：12 个任务通过。后续摘要字段改动后 core/views 类型检查再次通过。
- 最终 `pnpm lint`：9 个任务通过，存在仓库原有警告。
- 全量前端工作区测试分别执行，Vitest 使用 `--maxWorkers=8`：core 179 文件 / 2309 项、views 484 / 6031、desktop 60 / 668、web 35 / 279、docs 3 / 16、UI Lab 8 / 46；Nuwa 18 项及 Harness 3 项通过。这些是全量运行时的计数；之后新增的契约/语言回归包含在上面的最终定向测试中，不冒充重新跑过全量。
- 浏览器使用真实共享组件与真实 API client，HTTP 边界提供明确夹具；en/zh-Hans × 1280px/390px 验证责任配置、差异、显式确认、键盘批准及固定版本详情，无页面脚本错误或横向溢出。不是完整应用或真实 Electron 验收。
- 661–669 迁移已在受管开发数据库应用；所有新增索引各占独立 concurrent migration，并登记失败索引恢复。使用现有缓存的固定 sqlc v1.31.1 重新生成，工作区删除图和清单包含全部四张新表。`git diff --check` 通过。

### 未宣称全绿的检查及环境边界

- `make test` 的环境包装器尝试启动 5432 上的既有 PostgreSQL 配置，端口已被占用，未进入测试。未停止或替换该实例。随后通过 `scripts/dev-env.sh exec` 在本工作区的受管数据库运行 `scripts/test-go.sh --race --only regular` 和 `--only agent`。
- 受管数据库全量 Go 检查中，唯一失败仍是前一任务已记录的 `TestWorkspaceDeletionManifestCoversPublicSchema`：当前库有 13 张不属于本分支的历史表。新增四表均已归类，`missing=[]`。未删除历史表，也未把其无关规则加入本次变更。其他 regular 包及带 CLI 防护的 agent 套件通过。
- 这 13 张表是 `model_execution`、`model_execution_event`、`training_access_denial`、`training_artifact`、`training_dataset`、`training_dataset_object`、`training_dataset_version`、`training_handoff`、`training_model_version`、`training_plan`、`training_plan_stage`、`training_project_policy_event`、`training_worker`。
- Go 全量检查使用工作区已有 Git 2.50.1 与 Go 1.26.9，未调用真实智能体 CLI。现有 Harness 的 Node >=24.9 提示仍保留，当前 Node 为 22.23.1；未因此改动依赖。
- 未运行实际 Electron、真实模型、真实训练/生产后端或完整应用 E2E。当前 API 端口的既有不匹配进程未被停止。

## 主智能体审查

基线 `c4c6887df`，按用户全局单智能体偏好分别完成两个审查轴，包含新增未跟踪文件。

- **Standards**：检查包依赖、服务器状态归属、边界 schema、人员与 UUID 来源、工作区事务/删除、concurrent 索引、翻译和原生控件。修复硬编码 G0 文案；没有未解决的本次标准问题。
- **Spec**：检查确切批准、重复/并发、不可变证据、无合格审核人的等待、撤权、源权限分离和后续复用。补足来源资格导致的等待、当前人员移除、复合游标时间相同及第二次发布的回归；没有未解决的任务 05 功能问题。上述历史数据库差异作为环境限制单列，不宣称全量后端通过。
