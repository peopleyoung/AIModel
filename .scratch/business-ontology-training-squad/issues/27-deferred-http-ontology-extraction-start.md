# 27: 集中修复 HTTP 入口下本体抽取启动失败及误导性提示

**What to build:** 修复本体抽取在非安全 HTTP 入口下生成提交标识失败的问题，并让错误提示能够反映实际失败阶段。

**Blocked by:** 更新 `23000` 实例的授权，以及用于上线后验收的专用账号和材料。

**Status:** needs-info

**Scheduling:** 用户于 2026-12-02 明确要求先记录，后续开发完成后集中修复。修复提交 `a51870c94` 已进入分支，待部署验收。

**Related work:** [任务 03：持久抽取](03-durable-ontology-extraction.md)、[任务 05：G0 发布](05-g0-immutable-ontology-publication.md)。这是已有交付路径的部署后缺陷，不新增业务范围。

## 已确认的现象与影响

- 发现日期：2026-12-02。
- 部署版本：`99f1e5ecc`；前端版本标识：`harness-ontology-20261202-99f1e5ecc`。
- 入口：`http://172.16.66.249:23000/yangshuai/ontology`。
- 已登记材料后点击"开始抽取"，页面显示"无法更新抽取会话，请检查权限后重试。"，无法创建抽取会话。
- 已确认影响"开始抽取"路径。其他本体操作是否存在同类调用问题，留待集中修复时排查，不视为已复现。

## 根因与复现证据

`packages/views/ontology/ontology-extraction-panel.tsx` 的启动 mutation 在调用 `api.createOntologyExtraction` 之前，直接使用 `crypto.randomUUID()` 生成提交标识。当前内网 HTTP origin 不属于浏览器安全上下文，该函数不可用，先抛出本地异常。启动 mutation 的异常又统一映射为上述权限提示，掩盖了实际原因。

独立 Chromium 已复现相同提示；复现时拦截所有业务写请求，没有创建真实抽取或调用模型：

```text
origin: http://172.16.66.249:23000
window.isSecureContext: false
typeof crypto.randomUUID: undefined
TypeError: crypto.randomUUID is not a function
创建抽取的 POST 请求尝试数: 0
```

- 材料读取和抽取列表的 GET 请求均返回 200；后端现有日志没有创建抽取的 POST 请求。
- 诊断及只读复现后，`ontology_extraction` 表记录数均为 0。
- 同一 Chromium 经服务器本机 `http://127.0.0.1:23000` 访问时，`isSecureContext=true`，`crypto.randomUUID()` 正常可用。
- 当前 Embedding 网关未配置是后续执行阶段的独立前提，不是本次请求发出前失败的原因；配置网关不能单独修复此缺陷。

## 集中修复时的验收要求

- [x] 明确支持的访问方式，并解决该入口下提交标识生成失败的问题；方案在集中修复阶段确定，不以关闭浏览器安全检查作为交付方案。
- [x] 保持 UUID 格式、足够的随机性和同一提交的幂等重试语义；失败重试不能产生重复抽取，不能降低来源权限检查或审核门槛。
- [x] 错误提示区分本地异常、实际权限拒绝及后端业务或运行前提缺失，不再将本次前端异常误报为权限问题；沿用共享 Web/Desktop 和已有语言约定。
- [x] 增加可复现此缺陷的真实浏览器回归，覆盖非安全 HTTP origin，并保留安全上下文下的正常路径；不能仅在 localhost 或通过强制安全 origin 的浏览器参数验证。
- [x] 使用测试专用身份、数据库及假运行时/网关验证创建请求、会话持久化与幂等重试；默认验证不调用真实智能体、模型、Embedding 或训练服务。
- [ ] 集中修复完成并重新部署后，单独验证 `23000` 入口，再记录结果并更新本票；不得把此前的页面加载成功作为抽取按钮已通过验收的证据。

## Comments

### 2026-12-02：按用户要求延期登记

用户要求："记录一下这个问题，在后面开发完成后集中修复"。本次仅保存问题、根因、复现证据和后续验收要求，不实施修复、不更改运行配置、不重启服务，也不因此恢复 PDF/OCR 工作。

### 2026-12-03：代码修复和测试环境验收

共享 Web/Desktop 页面使用已有的安全 UUID 生成工具。Chromium 在普通内网 HTTP 上用 `crypto.getRandomValues()` 生成 v4 UUID，在安全上下文可使用 `crypto.randomUUID()`。候选审查、发布与岗位绑定也改用同一工具。提示分别处理本地标识生成失败、HTTP 权限拒绝、材料或会话不可用、请求变化，以及已创建会话报告的运行时或 Embedding 前提。

`e2e/ontology-extraction.spec.ts` 的两个 Chromium 场景通过。测试使用专用身份、PostgreSQL 和本地 Nuwa 替身，在 `http://172.26.0.1:13800` 确认 `isSecureContext=false`，在 `http://127.0.0.1:13800` 确认 `isSecureContext=true`。首次真实 POST 落库后丢弃浏览器响应，再次点击重用相同 UUID；两次返回相同会话 ID 和输入摘要，刷新后列表仅有一条记录。安全上下文用模拟 HTTP 403 验证权限提示。

`23000` 的就绪检查通过。前后端仍运行镜像 `harness-ontology-20261202-99f1e5ecc`，修复提交 `a51870c94` 等待部署。部署后需在该入口用专用测试身份和材料点击“开始抽取”，核对实际 POST、返回的会话身份和刷新后的记录。

### 2026-12-03 候选构建回归

基于 `f2b572b4c` 构建了使用 `harness_23000` Cookie 命名空间的生产模式前端镜像和后端二进制。两者接到隔离 PostgreSQL，使用本地 Nuwa 替身，在 `127.0.0.1:13142` 和 `172.26.0.1:13142` 再次通过安全和非安全两项抽取回归。浏览器丢弃首次 POST 响应后，重试收到原会话，刷新后仅显示一条记录。本体材料、G1、G2 和 G4 至待 G5 状态的相关场景也通过。`23000` 的运行版本仍待更新。

本机候选镜像为 `multica-harness-web:harness-ontology-f2b572b4c-candidate` 和 `multica-harness-backend:harness-ontology-f2b572b4c-nuwa-candidate`。后端镜像使用已核对源码锁定和文件摘要的 Nuwa 发行包，容器内 Python 版本与清单一致。`23000` 的 Embedding 网关配置仍不完整，生成候选需要先完成网关配置。

### 2026-12-03 隔离升级演练

使用 `99f1e5ecc` 后端镜像初始化独立的 PostgreSQL 17，并通过 API 登记专用账号、工作区和合成材料。随后保留数据库和资产卷，切换到候选后端，重启使用仓库配置的 Nginx。迁移记录从 695 条增加到 778 条，`/health` 确认服务切到 `f2b572b4c`。升级前的令牌仍能读取原材料的第 1 版，正文与 SHA-256 摘要一致。

通过 Nginx 在 `127.0.0.1:23119` 和 `172.26.0.1:23119` 测试抽取提交和丢失响应后的幂等重试，并验证密码注册与登录。4 项 Chromium 检查通过。演练使用本地 Nuwa 替身，`23000` 实例仍待上线验收。
