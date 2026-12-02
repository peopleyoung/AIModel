# 共享业务本体驱动训练小队全流程：功能规格

Status: ready-for-agent
Published: 2026-12-01

日期：2026-12-01。产品方案已确认；本文是实现规格，不表示功能已经实现或生产已经启用。

范围更新（2026-12-02）：用户确认暂不做 PDF 和 OCR。首期材料入口限定为已登记的不可变文本快照；PDF/二进制材料导入、原件页码或版面回溯及受管 OCR 另列为[暂缓任务 26](issues/26-deferred-pdf-ocr-intake.md)，不阻塞文本范围的任务 03 完成及[任务 04 候选审阅](issues/04-evidence-backed-candidate-review.md)。需要使用 PDF 或扫描材料时，人员须先在平台外转换、核对文本并登记来源；当前证据固定的是提交的文本，不代表平台已验证原件或识别质量。后续 G0、岗位绑定、训练及生产批准要求不变。

## Problem Statement

训练小队需要让已有成员围绕相同的业务定义，连续完成目标确认、数据准备、训练、评测、成果交付、生产上线、监控和反馈迭代。仅靠各成员的技能文本与对话交接，无法可靠说明“数据已就绪”“模型已通过”“可以上线”等结论分别对应什么证据，也无法保证跨岗位使用相同版本的定义。

当前平台已有官方 Harness 运行时、小队路由、技能和 MCP 接入，以及资产托管、专用预标注和受管训练基础。缺少的是从业务材料提取本体、发布与绑定本体、贯穿业务阶段的审核和交接治理，以及连接真实业务操作的完整闭环。女娲能够进行材料准备与本体构建，但其独立安装、对话确认和生成物不能直接代替平台的权限、人工批准或持久业务执行。

用户希望以女娲为本体抽取能力，服务已有智能体，让共同定义能够驱动真实操作，并在关键节点保留明确的人工作用。

## Solution

在现有 Multica 智能体机制中接入受管的女娲抽取与构建组件。抽取智能体通过现有推理运行时完成语义任务卡判断，形成具有来源、证据、未决项和实现缺口的本体候选；人员审阅后发布固定版本。

训练小队采用一份领域共同本体，以专业模块组织内容，为已有成员生成岗位视图和受限行为绑定。岗位共享业务含义，数据访问、凭据和执行权限分别校验。一个训练业务流程固定本体版本，并持久连接目标、数据版本、审核、训练运行、评测、交付、部署和反馈。

可执行行为必须映射到经过审核的真实接口。受控服务在执行前校验实际身份、批准内容、业务状态及权限；具有业务后果的约束必须在可信执行边界落实。普通描述、事件说明或流程文本不能被宣称为已经存在的规则执行器、事件总线或流程调度器。

| 检查点 | 人工决定 |
| --- | --- |
| G0 | 本体首次启用与关键规则变更 |
| G1 | 训练目标与验收口径 |
| G2 | 数据审核与固定 |
| G3 | 训练方案与资源批准 |
| G4 | 模型验收与成果交付 |
| G5 | 独立的生产上线批准 |

审核人按检查点配置，允许有资格的同一人兼任。G0 不在每次训练重复执行；G4 不能隐式批准 G5。首期对线上异常自动告警并暂停受影响服务的后续发布和灰度推进，保留现网服务；实际回滚由人工确认并核实结果。

最终交付覆盖完整成功路径，也覆盖数据返修、训练失败、评测不达标、拒绝、撤权、取消、上线失败、人工回滚和反馈进入新一轮的返回路径。

## User Stories

1. As a business owner, I want the existing training squad to use extracted business definitions, so that the full training lifecycle follows one agreed business model.
2. As a workspace member, I want business ontologies distinguished from inference configurations and trained model assets, so that I can understand what each item represents.
3. As an ontology extraction agent, I want to register procedures, policies, interface descriptions and examples, so that modeling starts from identifiable business materials.
4. As a domain maintainer, I want current implementation code distinguished from historical reference code, so that obsolete behavior does not silently become the business definition.
5. As an ontology extraction agent, I want to interpret database structures, API contracts and sample data together, so that objects and operations have supporting evidence.
6. As a reviewer, I want each source fixed by content and provenance, so that I know exactly which materials informed an ontology version.
7. As an ontology extraction agent, I want missing and contradictory materials surfaced, so that uncertain conclusions become explicit clarification items.
8. As a business expert, I want to resolve ambiguous terminology with recorded reasons, so that subsequent modeling uses the intended meaning.
9. As a domain maintainer, I want objects, behaviors, rules, events, scenarios and flows represented consistently, so that the ontology describes the complete business.
10. As an ontology extraction agent, I want to obtain semantic task cards and return structured answers through the existing agent runtime, so that modeling does not require another inference loop.
11. As a domain maintainer, I want answers rejected when their source task has changed, so that stale decisions cannot contaminate a rebuild.
12. As a reviewer, I want to follow a modeled element back to its evidence, so that I can assess the basis for the definition.
13. As a business owner, I want executable constraints distinguished from guidance and implementation gaps, so that I do not mistake written rules for enforced protections.
14. As a domain maintainer, I want schema and cross-reference validation before publication, so that incomplete or inconsistent packages cannot become usable versions.
15. As a reviewer, I want semantic and behavioral differences between ontology versions, so that I can understand their consequences before accepting a change.
16. As an authorized ontology reviewer, I want to approve the exact initial ontology or a material rule change at G0, so that the squad uses accepted business definitions.
17. As a domain maintainer, I want revisions published as new immutable versions, so that existing decisions and evidence remain reproducible.
18. As an auditor, I want historical ontology versions and their evidence retrievable, so that I can explain earlier agent decisions.
19. As a source owner, I want ontology consumption separated from access to raw materials and sensitive examples, so that sharing definitions does not expose restricted content.
20. As a squad member agent, I want a role view containing the definitions and scenarios relevant to my responsibilities, so that I can work without loading every specialist detail.
21. As a business owner, I want shared ontology definitions separated from behavior permissions, so that common knowledge does not grant additional powers.
22. As an agent participating in multiple squads, I want the correct binding resolved from the authorized task context, so that one squad does not overwrite another squad's business definitions.
23. As a squad leader, I want all handoffs in one training business process to use the same fixed ontology version, so that members interpret the work consistently.
24. As a domain maintainer, I want active processes migrated only through an explicit compatibility check, so that a resumed agent does not silently switch business meaning.
25. As an auditor, I want actions linked to the ontology, role binding and connector contract used, so that their authority and interpretation can be reconstructed.
26. As a business owner, I want to approve training objectives and evaluation criteria at G1, so that success is agreed before results are observed.
27. As a squad leader, I want a durable process record connecting objectives, stages, reviews and outputs, so that the business survives individual agent runs.
28. As a squad member, I want to resume from verified progress and current external state, so that interruptions do not erase completed work.
29. As a reviewer, I want rejected work returned to the relevant stage with reasons, so that corrections preserve unaffected progress.
30. As a squad leader, I want repeated notifications handled without duplicate external operations, so that collaboration does not create repeated training or deployment jobs.
31. As a workspace administrator, I want human reviewers configured per checkpoint, so that approval responsibility is explicit.
32. As an eligible reviewer, I want to cover multiple checkpoints when configured, so that a small team can operate without inventing additional people.
33. As a workspace administrator, I want reviewer assignments and permission changes protected from agent modification, so that agents cannot authorize themselves.
34. As a reviewer, I want each conclusion bound to the exact content and my authenticated identity, so that approval cannot be reused for another request.
35. As a squad leader, I want a process to remain waiting when no eligible reviewer is configured, so that missing governance does not become implicit authorization.
36. As an authorized person, I want approvals and access revocable, so that future execution responds to a change of authority.
37. As a reviewer, I want material changes to invalidate affected approvals, so that modified data or execution plans cannot rely on stale consent.
38. As a reviewer, I want the exact objects, parameters and consequences shown before confirmation, so that I can make an informed decision.
39. As a data specialist, I want source permissions checked before collecting or using materials, so that data preparation stays within authorized scope.
40. As a data specialist, I want complete source inventories and content checks, so that later datasets can be tied to the files actually used.
41. As a data specialist, I want preannotation coverage and unread or failed inputs recorded, so that partial work cannot be presented as a complete review batch.
42. As a data specialist, I want annotation imports to respect existing human edits and external concurrency limitations, so that automation does not overwrite corrections.
43. As a data reviewer, I want import receipts distinguished from human review evidence, so that successful delivery is not mistaken for annotation acceptance.
44. As a data specialist, I want the latest reviewed annotations recovered and verified, so that fixed datasets contain the accepted corrections.
45. As a data reviewer, I want confirmed negative samples distinguished from unread or failed samples, so that missing processing does not become false training data.
46. As a data specialist, I want labels, geometry, splits and leakage conditions checked before fixing inputs, so that training and evaluation use coherent data.
47. As a data maintainer, I want changed annotations, label mappings or splits to create a new content version, so that accepted versions remain unchanged.
48. As an authorized data approver, I want training use approved for the exact input manifest, so that data-use authority is neither inferred nor broadened.
49. As an asset user, I want catalog publication, content verification, human review and training authorization displayed independently, so that published metadata is not mistaken for training readiness.
50. As a training specialist, I want exact dataset, base-model and evaluation versions selected, so that the execution inputs are unambiguous.
51. As a training specialist, I want a plan fixing code, environment, configuration, resources and stopping conditions, so that reviewers can assess the actual execution.
52. As a training reviewer, I want G3 approval limited to the fixed plan, so that it does not authorize unlimited tuning or resource consumption.
53. As a squad member agent, I want approved requests executed through a trusted service without receiving human credentials, so that automation preserves actor accountability.
54. As a training specialist, I want repeated submission of the same run to identify the same durable job, so that response loss does not consume resources twice.
55. As a training specialist, I want the existing job found after coordinator restart, so that monitoring and collection can resume.
56. As a training specialist, I want materialized inputs verified against their fixed manifests, so that the executed data matches the approved data.
57. As an authorized operator, I want cancellation intent distinguished from confirmed external termination, so that I know whether computation has actually stopped.
58. As a business owner, I want membership, input authorization and plan validity rechecked before dispatch, so that revoked work cannot start.
59. As a training specialist, I want uncertain external results reconciled before another submission, so that timeouts do not create duplicate effects.
60. As a model maintainer, I want verified training outputs registered as candidate model versions, so that successful execution does not automatically imply acceptance or publication.
61. As an evaluator, I want reported metrics identified by their actual source, so that executor-reported results are not presented as independent certification.
62. As an evaluator, I want comparisons to preserve fixed testing protocols, datasets and execution conditions, so that apparent improvements are meaningful.
63. As a squad leader, I want failures and error examples associated with their inputs and runs, so that the appropriate specialist can propose the next iteration.
64. As a model reviewer, I want G4 acceptance tied to a fixed model and the original criteria, so that the quality decision is explicit.
65. As a production owner, I want an accepted model to remain undeployed until separately approved, so that quality acceptance does not authorize a production change.
66. As a deployment specialist, I want a request fixing the model, serving program, configuration, target, rollout and rollback plan, so that the production change is reviewable.
67. As a production reviewer, I want a separate G5 decision for the exact deployment, so that the target environment and operational impact are explicitly authorized.
68. As a production reviewer, I want changes to the deployment model, target or configuration to require renewed approval, so that a different release cannot reuse my decision.
69. As an operator, I want deployment progress based on the external job and observed service state, so that an accepted request is not reported as a healthy release.
70. As an operator, I want service health and resource signals distinguished from proven model-quality changes, so that drift indicators lead to investigation rather than unsupported conclusions.
71. As a production owner, I want incidents to raise alerts and pause subsequent releases for affected services without shutting down the current service, so that automated protection has a clear scope.
72. As an authorized operator, I want to confirm the current deployment, rollback target and impact before rollback, so that each rollback is deliberate.
73. As an operator, I want rollback completion verified against actual external state, so that submission alone is not reported as recovery.
74. As a production owner, I want release progression restored only after an authorized person verifies incident handling, so that alerts cannot be bypassed by a routine retry.
75. As a data owner, I want online examples and feedback to retain provenance and access restrictions, so that collection does not remove their original boundaries.
76. As a data reviewer, I want feedback corrected and reviewed before becoming a new dataset version, so that user comments are not treated as ground-truth labels.
77. As an evaluator, I want fixed test sets protected from silent feedback insertion, so that future results remain comparable.
78. As a squad leader, I want feedback to produce traceable improvement proposals and iterations through the same gates, so that continuous improvement preserves governance.
79. As a Web or Desktop user, I want shared structured screens for sources, modeling, differences, bindings, reviews and operations, so that critical decisions are inspectable outside chat history.
80. As a client user, I want missing fields and unknown server states handled conservatively, so that version differences cannot accidentally enable a write.
81. As an operator, I want unavailable parsing, embedding, training or deployment capabilities reported with actionable prerequisites, so that the system does not pretend a backend exists.
82. As a workspace owner, I want credentials and sensitive configuration excluded from prompts, published packages and business errors, so that connecting services does not expose their secrets.
83. As a release owner, I want synthetic acceptance distinguished from real integration and production acceptance, so that test evidence accurately describes what was verified.
84. As an auditor, I want objectives, data, reviews, runs, models, deployments and feedback connected in one traceable history, so that the full business chain can be explained.
85. As a workspace member, I want cross-workspace reads and writes rejected regardless of supplied identifiers, so that ontology-driven operations preserve tenant boundaries.
86. As an operator, I want parsing and build requests confined to managed inputs and outputs, so that model-supplied paths or commands cannot expand execution scope.
87. As an ontology maintainer, I want long parsing and construction work to expose durable status, cancellation and recovery, so that a tool timeout does not lose the extraction process.
88. As a supported-language user, I want the shared review controls and status meanings consistently translated, so that I can make the same informed decisions across supported interfaces.

## Implementation Decisions

1. **已有运行时与智能体**：继续使用官方 DeepSeek Harness 的模型推理与会话循环，复用小队路由、技能物化和任务级 MCP；首期服务已有成员，不另外生成或部署新的业务智能体。
2. **引擎接入**：以版本固定、可重建依赖的受管 Python 组件承载女娲解析、聚类、构建与校验。模型判断通过宿主取卡和结构化回填完成，embedding 是单独配置的受控模型能力。不得把独立用户安装脚本或用户 profile 合并作为平台安装方式。
3. **兼容性先行**：平台与女娲声明的 Harness 版本不同，先通过固定样例和假模型工具链确定所需能力是否兼容，再决定依赖调整；不为照搬安装流程直接升级整个平台。
4. **本体服务模块**：负责材料快照、抽取会话、构建批次、证据、待判断卡、本体候选、校验、审阅、不可变发布与版本差异。公开接口使用业务标识，由服务端解析工作区和受管位置，拒绝任意路径、命令及越权来源。
5. **抽取恢复契约**：首期文本快照的准备、向量化和构建采用有持久身份的提交、查询、取消与恢复操作；一次 MCP 超时不代表工作丢失或可重新创建。同一修订的语义答案必须绑定卡片和输入摘要，输入改变后失效。PDF 导入及 OCR 的同类契约在暂缓任务 26 恢复排期后单独实现和验收。
6. **输出格式**：保持女娲六模型——对象、行为、规则、事件、场景、流程——以及 IO、用例和 manifest 的九文件业务本体包。女娲自身的设计本体与客户业务本体分开保存和授权，不混用其他工具的七模型定义。
7. **版本证据**：已发布版本不可变。平台另行记录材料、元模型、引擎、角色消费包和连接器契约的版本或摘要，不假设女娲已有单一指纹覆盖所有证据。固定已发布快照用于历史解释；不要求语义模型重跑得到逐字相同结果。
8. **共同语义与岗位视图**：训练领域的共同对象、状态和规则有唯一业务归属；数据标注、训练实验、评测交付及部署反馈按模块组织。岗位视图选择共同定义，不复制后任意覆盖。首期不建设隐式跨本体合并器，也不要求新增图数据库。
9. **绑定契约**：按智能体和已授权业务上下文解析本体版本、岗位视图、行为范围、消费包与连接器契约。相同智能体在其他小队的绑定不受全局覆盖。一个活动业务流程内的交接与续跑维持固定版本；迁移需要显式兼容性审核，撤权仍即时生效。
10. **行为映射模块**：每个可执行行为明确真实工具或接口、输入输出转换、关键检查、幂等能力及结果回查方式。未绑定或未实现的行为显示缺口并阻止执行。生成的代码和本体中的实现声明不能自动获得生产执行资格。
11. **规则执行边界**：区分可信边界执行的硬约束与供智能体理解的指导规则。关键约束优先由真实系统在写入时原子校验，必要时使用版本条件写入；先查询再写入不能被当成原子保护。女娲当前事件和流程文档面不等于已经具有自动调度能力。
12. **训练业务流程模块**：建立贯穿目标、阶段、审核、交接、数据、运行、评测、部署和反馈的持久业务身份，独立于聊天、智能体任务、预标注工作流和单次训练运行。采用薄的领域协调层，引用既有领域服务，不复制它们的执行状态机。
13. **审核模块与责任**：G0–G5 分别配置有资格的人工审核人，允许兼任。管理审核人配置受现有权限约束，智能体不能代签、改审核人或降低检查条件。没有合格审核人或批准失效时保持等待或受阻，不隐式放行。
14. **批准契约**：批准绑定实际人员、业务主体、动作、内容摘要、相关本体及连接器版本、目标状态、有效范围和唯一操作身份。退回、拒绝、撤销、过期及修改引起的失效保留历史记录；重新执行前复核当前权限和证据。通知或普通同意文本不能替代认证审核。
15. **权限与执行意图**：智能体提出待审意图，由受控服务验证有效人工批准并执行确切请求，同时记录发起智能体与批准人员。保留现有资产写入、发布及输入训练授权的权限边界，不能透传人工 token、伪装人工身份或全局解除机器写入限制。
16. **绕行控制**：服务端的业务授权覆盖可到达的写路径；为相关运行限制 shell、携带业务凭据的环境变量、原始写工具和通用 API 绕行。共同本体、岗位视图和提示词均不作为单独授权依据；工作区身份从可信运行上下文取得。
17. **数据场景与状态语义**：复用附件、资产托管与现有预标注能力。保留材料导入、人工审核、内容核验、目录发布与训练授权各自含义；允许资料不全的历史成果登记和目录发布，但不因此获得训练资格。人工修改、标签或 split 改变应形成新版本。
18. **标注集成限制**：当前图像业务默认沿用预标注、人工修正、回收最新结果和固定版本流程；其他数据类型通过实际适配接入。导入必须核实覆盖、类别与几何并回读结果。下游缺乏原子条件写时，必须满足隔离写入或改用安全接口的部署前提；不能声称仅凭一次人工点击解决并发覆盖。
19. **训练方案与运行**：复用已有专用持久训练身份及可信执行器协议，固定数据和基础模型版本、代码、环境、配置及资源条件。输入 manifest 的训练授权独立于 G3 规格批准；首期按固定规格批准，不开放无限调参、无限重训或任意命令入口。
20. **训练恢复与产物**：固定 run 身份跨重试和重启复用，执行器提供幂等创建、状态回查和可确认取消。调度前再次检查租约、权限与授权。可信协调器核验产物后登记候选模型，保留为草稿和审核未知，不自动推导人工验收、发布或部署。
21. **评测模块**：固定测试数据、split、协议、代码、环境和设备；保留 executor_reported 等真实来源。提供同口径比较、错误分析与验收依据，但不把记录格式通过解释为独立质量认证，不提供跨口径直接排名。
22. **模型与部署分别建模**：G4 对固定模型作质量验收，G5 对固定模型、服务程序、配置、目标环境、灰度、验证条件和回滚方案作上线批准。模型内容版本与部署身份分别保存；任一关键部署输入改变须重新批准。
23. **部署与异常模块**：通过受控连接器执行生产变更，保存外部身份并核实服务状态。异常自动告警并冻结受影响目标的后续发布与灰度推进，保留当前服务。每次实际回滚另取人工确认，回查真实结果后报告完成；恢复发布也需有资格人员核实处置结论。
24. **外部不确定性**：外部写入超时或响应丢失先记录结果待核实，通过固定身份回查；不得盲目重新提交。缺少可靠幂等、查询、取消或并发保护能力的接口保持明确的人工处置或不可自动执行边界，不虚构完成状态。
25. **反馈闭环**：监控信号、线上样本和人员意见形成带来源与访问范围的问题或候选材料。漂移不直接证明质量下降，反馈不直接成为正确标签；修正后形成新数据或计划，并继续通过相关检查点，不静默污染固定测试集。
26. **持久数据与 API**：增加本体、本体版本、抽取会话、证据、审核、岗位绑定、训练业务流程及部署反馈等概念记录，优先复用已有实体与存储能力。所有领域边界复核工作区和资源关系；SQL 迁移不加外键或级联，所有新索引使用独立 concurrent migration，查询变化同步生成 sqlc。
27. **客户端契约**：公开响应有明确 schema、分页及兼容性处理；缺失字段和未知枚举保守解释。服务器数据由 TanStack Query 管理，Zustand 只保存适当客户端状态。Web/Desktop 共用业务页面与逻辑，平台层负责路由接线；支持既有语言。
28. **敏感内容与实际隔离**：凭据由可信服务或运维侧管理，不进入本体包、提示、公开来源快照或任意错误正文。受管目录、任务令牌和普通 shell 权限不被描述成操作系统或租户隔离；实际部署边界单独验证。
29. **配置与启用**：实际审核人员、资源预算、模型端点、训练执行器、部署后端、监控阈值和恢复条件从环境核实或由有权限人员配置，缺项时明确显示尚未具备执行条件。不自动修改已有成员、开启真实计算或进行生产变更。
30. **交付边界**：以已确认词汇及三项已接受架构决定为约束：目录发布与核验分离、受管训练独立持久运行、训练小队共同本体与岗位视图。详细实体字段、接口名称及依赖选择在各工作包契约设计时确定，不为尚未核实的环境填入猜测值。

## Testing Decisions

1. **一个主要业务测试边界**：优先通过已有工作区业务 HTTP API 驱动领域操作，使用真实测试数据库和现有数据库 fixtures，校验响应、持久结果及外部可观察效果。新本体、审核和流程能力接入同一业务边界，不另造仅供测试使用的内部控制接口。
2. **只测试外部行为**：好测试能说明用户或外部系统观察到什么，例如未批准的发布没有发生、改参数后批准不再有效、重启后仍找到同一作业。不要把私有函数调用顺序、内部字段布局、提示词含某句话或全量生成文本快照当作业务正确性证明。
3. **复用既有测试先例**：沿用已有受管训练集成测试处理固定输入、规范化配置、响应丢失、租约 fencing、撤权、取消和产物登记的方式；沿用预标注测试处理快照、覆盖和导入核验的方式；沿用资产工具测试处理任务身份绑定、工作区越权、错误脱敏和受限运行隔离的方式。
4. **本体构建与适配**：在受管组件协议这一外部边界提供固定材料与确定的任务卡答案，验证可查询阶段、取卡/回填、来源引用、未决项、九文件包、跨文件引用、失败停止和恢复。测试输入改变后拒绝过期答案；不得把开发用伪向量当成生产语义编码通过。
5. **共同本体与绑定**：从实际运行领取和消费包解析入口验证各岗位得到相关定义、行为和固定版本。覆盖跨岗位交接、同一智能体参与不同小队、升级对新旧流程的影响、显式迁移、不兼容绑定与撤权。依据已有技能包解析和队长 briefing 测试保持平台接线真实。
6. **审核矩阵**：通过业务 API 参数化覆盖 G0–G5、各节点审核人、同一人员兼任、缺少资格、未配置、拒绝、退回、撤销、过期及内容改变。关键断言为受控服务是否允许确切操作，而不是界面是否显示通过文本。验证智能体不能修改审核人或自我批准。
7. **数据与训练闭环**：使用测试创建的假解析/模型/执行器边界，完成目标到固定数据、G3、持久训练与候选模型的正常路径。覆盖未审核数据、来源变化、split 变化、坏 manifest、跨工作区标识、授权失效、状态竞争、取消未确认和重复结果；真实业务校验保持在服务/API 层。
8. **评测与验收**：验证固定口径与真实来源保存、指标有限且格式合法、未知审核不能被覆盖、不同口径不能直接排名，以及 G4 只接受指定模型。覆盖评测失败和错误分析退回，不以模型实际优劣作为默认测试的不稳定断言。
9. **生产变更**：在部署连接器这一外部系统边界使用测试专用后端，验证无 G5 不发布、批准后改目标/配置被拒绝、外部接受不等于健康、响应丢失按原身份回查。异常后后续发布与灰度受阻，现有服务不被自动关闭，人工确认前不回滚，确认后仍需核实实际结果。
10. **反馈与回路**：验证告警与真实质量结论分开、反馈来源及权限保留、修正形成新版本、固定测试集不被修改，以及新一轮仍受对应审核与资源条件限制。
11. **适配层只测职责**：MCP 测试负责可信身份注入、参数 schema、工具可达性及禁止绕行；客户端 schema 测试负责缺字段、未知枚举和畸形响应；共享组件测试负责展示、可访问性、确认内容和交互接线。不要在各层重复整套业务状态矩阵。
12. **少量端到端验收**：复用已有 TestApiClient 进行隔离设置与清理，以共享页面完成一次抽取到绑定/阶段审核主路径，以及 G4 已通过但 G5 尚未批准时的阻断路径。Web/Desktop 均验证路由入口；没有实际 Electron 或真实外部后端验收时如实标记。
13. **测试替身范围**：仅替换系统外部的模型、女娲进程协议、训练与部署连接器等边界，不依赖用户安装的真实智能体 CLI、个人账号、真实 GPU 或生产发布。官方运行时使用既有假模型验证机制，真实智能体烟测继续遵守仓库单独授权与开关要求。
14. **实现阶段验证**：按变更范围执行仓库约定的后端、前端类型/规范/测试和端到端检查；SQL 变化完成生成。区分默认离线/合成验收、真实连接器集成和生产验收，报告实际运行与跳过内容。此次规格整理仅做文档结构、链接和空白检查，不声称上述功能测试已经执行。

## Out of Scope

- 当前首期的 PDF/二进制材料导入和 OCR；按 2026-12-02 用户决定暂缓至任务 26，不作为文本候选审阅、发布及绑定的前置依赖。
- 首期自动生成、安装或部署新的业务智能体；开发过程不创建或调度子智能体。
- 重写官方模型推理循环、引入第二套聊天运行时，或开启独立插件安装、用户 profile 合并和运行时交互审批。
- 为每个岗位复制独立本体并建设通用语义合并器，或先行建设通用图数据库和跨领域本体市场。
- 自动将所有自然语言规则编译成可执行策略，或把事件与流程文档直接变成通用事件总线/工作流引擎。
- 自动运行本体包携带的任意代码、命令，或未经过审核和部署的生成实现。
- 将本体可见性视为源材料、全部业务实例、凭据或写权限的授予。
- 把目录发布、标注导入、训练成功、模型验收、上线批准合并成同一种通过状态。
- 无边界自动调参、无限重训、首期无人确认的自动回滚，以及用线上反馈直接制造正确标签。
- 通过发布本规格自动修改已有智能体配置、分配执行任务、启动真实训练、使用真实模型账号或改变生产服务。
- 首期 Mobile 独立业务界面；共享类型和服务契约不等同于 Mobile 功能交付。
- 在没有实际部署证据时承诺 GPU 配额、TB 级性能、生产 SLA、跨节点共享存储或操作系统沙箱已就绪。

## Further Notes

### 已确认的交付顺序

| 阶段 | 可验收交付 |
| --- | --- |
| P0 | 固定女娲来源与依赖、受管 Python 环境、SDK/MCP 兼容验证、固定材料取卡/回填与本体产出、实际缺口清单 |
| P1 | 抽取会话持久化、证据、审阅、固定发布版本及差异 |
| P2 | 既有成员绑定、G1/G2、数据与标注链路及固定数据版本 |
| P3 | G3、输入授权、真实训练适配、提交监控、恢复取消与候选产物 |
| P4 | 固定评测、G4、成果交付、失败分析与迭代 |
| P5 | 跨岗位恢复、版本迁移、撤权、权限与审计闭环 |
| P6 | 生产连接器、独立 G5、灰度监控、人工确认回滚及反馈回流 |

阶段划分用于安排实现和验收，不缩减全流程目标。真实训练适配与生产环境分别验收；默认测试和合成通路不能代替这两项。即使代码可运行，实际审核人员、端点、后端、资源和监控策略未配置时也不能报告业务已启用。

### 当前已知前提

- 女娲当前是无可锁定 Git 提交的目录快照，正式纳入需固定来源归档和依赖摘要。
- 现有平台与女娲声明的 SDK 版本不同，兼容结论来自 P0 验证。
- 当前女娲随附 Python 环境不能直接作为可移植发行物，需要可重建环境。
- 当前聊天模型连接不自动提供 embedding；该通道须单独配置并标明外发边界。
- 已有受管训练基础不代表真实训练器已经部署，现有普通智能体资产工具仍只读。
- 当前 CVAT 人工审核完成不自动恢复平台运行，导入并发保护还受外部接口能力限制。
- 本体实现落点与业务规则必须对照实际代码和契约验证，不能仅以引擎自检通过证明全部语义已经执行。

### 规格来源与发布状态

本文综合本次已确认的方案、项目领域词汇和三个已接受的领域架构决定。测试入口沿用既有 API、持久训练、预标注、技能包和共享界面测试先例，本次不新增访谈。

本规格已发布到项目的本地 Markdown 议题平台，分诊状态为 `ready-for-agent`。本文件是正式规格；讨论与后续记录追加于此。该状态不自动分配智能体、拆分实现任务或启动真实作业。
