# Native 图片输入授权修复计划

状态：代码修复、自动化验证和部署完成；隔离真实任务验收待完成。部署未触发业务任务或模型调用。

## 问题与证据

Native 图片输入目前同时承担两种职责：checkpoint 中的持久历史用于恢复与授权，模型请求中的消息则需要携带实际图片数据。两种表示在服务端校验前被混用，导致已由工具选择的图片请求可能被拒绝。

当前链路如下：

1. `read_image` 的成功结果被 `appendSelectedImages` 转成 checkpoint 消息中的 `ImageRef`。
2. daemon 构造模型请求时，根据引用解析图片数据；旧实现从请求副本清除 `ImageRefs`，新实现保留引用并同时携带图片数据。
3. `validateNativeInferenceRequest` 检查任务 claim、session、lease，并要求请求消息与持久 checkpoint 投影匹配。
4. 服务端按 checkpoint 比较规范历史；旧请求去掉引用后无法与持久 checkpoint 对齐。新请求保留引用后，服务端还会验证图片载荷与引用摘要相符。

源码位置：[daemon 图片 hydration 与选择逻辑](../../server/internal/daemon/engine/engine.go)、[服务端推理校验](../../server/internal/handler/native_inference.go)。实现前应再核对当前分支代码和具体失败运行；本文的链路结论是源码层面的，不代表线上每个图片错误均由此触发。

## 设计依据

Codex 在提交图片时先快照会话中的 image data URL，再从会话输入构造模型请求。可借鉴的是在模型调用边界形成稳定输入快照；Codex 没有 Multica 这一层服务端 checkpoint/claim 授权边界，因此不能照搬其授权模型。

deepseek-harness 将追加式会话日志作为事实源，图片保持结构化引用；需要因预算省略图片时，先写入 `image/offload` 事件，再从日志投影生成模型输入。可借鉴的是区分规范历史和模型可见投影，并将投影变换显式化、可恢复。

Multica 应保留引用形式的持久历史。远程执行环境的文件不一定能由 API 服务端直接读取，因此 daemon 传送已解析图片数据是必要的；服务端校验图片引用属于 checkpoint，并以 SHA-256 验证 payload 与引用绑定后，才在内存副本上生成 provider 输入。不能只放宽 `MatchesMessages` 或信任 daemon 提交的图片 URL / base64。

## 目标与边界

- 已授权的图片引用可转换为模型可见图片输入，正常进入 provider 请求。
- 模型输入只能来自当前活动运行、当前 claim/lease 和持久 checkpoint 中已验证的引用。
- 持久 checkpoint 继续保存可恢复的 `ImageRef`，不写入临时下载 URL、base64 或 provider 专属 payload。
- 图片解析失败、引用越权、运行 claim 失效或历史不匹配时，在产生模型调用前拒绝。
- 保留工具执行边界：未经完整校验的模型响应不执行任何工具调用。

本计划只处理 Native 图片输入授权与模型输入投影，不扩大到附件 API 的一般授权重构、图片压缩策略或上下文预算优化。

## 修复方案

### 1. 分开规范历史和 provider 输入

将服务端收到的规范请求历史与最终发送给模型的输入表示分成两个阶段：

1. 从请求解析声明的历史、工具、图片引用及对应的解析后图片载荷。
2. 校验用户/工作区访问、任务仍是活动 claim、session 归属、当前 lease 与 generation。
3. 从 checkpoint 读取持久历史，检查请求历史与该历史一致。媒体引用参与规范历史比较；解析出来的图片载荷不参与比较，但必须按位置与数量绑定到引用。
4. 对每个图片引用确认其存在于持久 checkpoint，并验证图片载荷 SHA-256 等于引用摘要。附件 ID 继续走现有服务端范围授权与解析逻辑。
5. 在内存副本中移除已验证图片引用，保留图片载荷供 provider 使用；沿用总数、单项大小、允许的媒体类型和请求大小限制。
6. 在发送付费模型请求前再次确认 claim/lease 未变化，或使用现有请求生命周期中等价的并发保护，防止校验后运行所有权已转移。
7. 将派生输入交给 provider；checkpoint 仍只保存规范历史。

沿用现有 `NativeRequest`，由 daemon 同时发送规范 `ImageRef` 与解析后 `ImageInput`。服务端从历史比较中规范化剥离图片数据，但只在引用位置、数量和 SHA-256 完全绑定时接受；旧 daemon 仅传图片数据时，可按 checkpoint 对应位置推导引用并执行相同 hash 校验。

### 2. 把媒体绑定到授权历史

- 每个选择都必须能追溯到 checkpoint 中的 `ImageRef` 或受支持的附件引用，不能仅凭客户端提交的 URL、存储路径或任意 ID 加载。
- 绑定时校验媒体所属 workspace、任务/运行范围、用户可见性及当前工具结果；拒绝跨运行、跨工作区和已失效引用。
- daemon 在执行环境中读取图片时校验文件摘要；服务端再次校验传输载荷摘要，确保请求图片与持久引用绑定。
- 对重试或恢复使用同一份 checkpoint 引用重新派生输入；不要把已解析的临时载荷写回持久历史。
- 错误响应只返回稳定错误类别，不回显签名 URL、存储路径、base64 或凭据。

### 3. 保持原子性和恢复语义

- 授权和 hydration 任一步失败，不写入新的用户/assistant 消息，不推进 checkpoint，不创建可执行的部分工具步骤。
- Provider 请求成功后沿用当前模型调用账本与 checkpoint CAS/确认流程。
- 若 provider 响应不完整，继续使用现有规则拒绝执行部分工具调用；本修复不改变输出截断恢复策略。
- 并发 claim 变化、lease 过期和重复请求继续返回各自现有的稳定错误，不得降级成媒体错误或绕过授权。

## 实施阶段

1. **协议与投影（完成）**：沿用 `NativeRequest`，daemon 同时发送规范引用和解析图片；checkpoint 不保存解析后的 payload。
2. **服务端授权与 provider 投影（完成）**：推理 handler 先验证 claim/lease 与 checkpoint 历史，再按引用位置、数量和 SHA-256 绑定图片载荷；附件仍走既有范围授权和 hydration，调用 provider 前只在请求副本中移除 `ImageRef`。
3. **daemon 调用整理（完成）**：daemon 保留引用；较早图片批次保留引用但省略重复图片载荷。
4. **自动化回归（完成）**：LLM、agentstate、daemon engine 包测试通过；handler NativeInference 测试覆盖合法图片、缺失/篡改图片、授权拒绝及 provider 收到图片 data URL。
5. **隔离运行验收（待做）**：在非生产隔离任务中使用受控图片，确认 checkpoint 保留引用、provider 收到图片、智能体能基于图片完成后续步骤。检查账本、checkpoint 与错误日志，不读取或输出真实用户图片内容。
6. **部署与观察（已部署，持续观察）**：2026-11-16 部署标签 `harness-native-image-auth-20261116t034322z`。API readiness、四个实例容器、Native daemon 新版本在线、数据库迁移集合及工作区模型配置检查通过；其它 72 个容器状态未变。私有发布证据位于 `.multica/harness-deploy/rollout-native-image-auth-20261116t034322z/`。部署时没有 queued/running 任务、活动模型调用或有效 session lease；未触发真实模型任务。

## 回归测试矩阵

| 场景 | 预期结果 |
| --- | --- |
| checkpoint 中有已授权图片引用，请求携带对应选择 | 服务端接受；provider 输入含解析图片；checkpoint 仍保留引用 |
| 请求改变文本、顺序或引用，与 checkpoint 不一致 | 在模型调用前拒绝；不写入 checkpoint，不产生 provider 请求 |
| 提交未出现在 checkpoint / 成功工具结果中的图片 ID | 拒绝且不产生 provider 请求 |
| 引用属于其他任务、运行或 workspace | 拒绝；不泄露资源是否存在或内部位置 |
| 图片被删除、不可读、格式不支持或解析超时 | 返回对应稳定错误；不推进运行状态或写入部分模型步骤 |
| claim generation 改变、lease 过期或 session 不匹配 | 沿用现有授权错误；不 hydration 或调用 provider |
| hydration 后到发请求前 claim 失效 | 不产生未授权 provider 调用；验证并发保护确实覆盖此窗口 |
| 同一合法请求恢复/重试 | 从规范 checkpoint 再次派生相同授权输入，不持久化临时 payload |
| Provider 返回不完整响应并含部分工具调用 | 不执行任何部分工具调用，保留现有失败语义 |
| 无图片的普通 Native 推理 | 行为、请求结构和 checkpoint 兼容性不回归 |

测试至少覆盖 handler/service 授权矩阵、daemon 请求构造，以及 provider stub 收到的最终多模态输入。默认测试使用本地假媒体和 fake provider，不调用用户安装的 CLI 或真实模型。

## 验收标准

- 合法的 checkpoint 图片引用可完成服务端授权、hydration 和模型调用。
- 任意未绑定或越权媒体在 provider 调用前被拒绝，且不改变持久 checkpoint。
- 请求文本与规范历史不一致时仍被拒绝，图片处理没有削弱历史一致性检查。
- checkpoint 只保存规范引用；重启恢复不依赖临时 URL 或内存中的媒体 payload。
- claim/lease 竞争、无图片调用和不完整响应测试通过。
- 隔离真实任务证明端到端图片输入有效；发布物、服务健康和发布前后任务状态有可核验记录。

## 风险与待实现时确认

- `ImageRef` 与附件选择可能存在多种来源；实现前需列出所有生产者、checkpoint 序列化形式和可过期字段，不能只修 `read_image` 单一路径。
- claim/lease 的二次检查应复用现有锁、事务或 generation fencing 机制；增加一次非原子查询不足以消除竞争。
- 当前 `MatchesMessages` 的比较语义可能同时承担顺序和内容完整性保护。改造应针对媒体字段定义规范化比较，不能整体跳过消息校验。
- 多模态请求在 provider 适配器之间的编码方式不同。授权层应输出平台内部媒体对象，由现有 adapter 负责协议编码。
- 隔离真实任务属于真实模型测试，须在用户明确要求后执行；代码层 fake-provider 回归测试不受此限制。

## 相关资料

- [运行错误排查](native-runtime-errors-20261114.zh.md)
- [恢复机制对比与建议](native-runtime-recovery-comparison.zh.md)
- [附件与运行验收](native-runtime-attachment-acceptance.zh.md)
