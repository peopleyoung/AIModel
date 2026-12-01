# 女娲受管抽取探针验收

任务：[01：验证 Nuwa 在平台内完成一次最小本体抽取](../../.scratch/business-ontology-training-squad/issues/01-nuwa-managed-extraction-probe.md)。验收日期：2026-12-01。

## 结论与边界

已有官方 Harness 的同一推理循环，可以通过任务级 MCP 工具取得女娲原始任务卡、提交结构化回答，并调用原始 C11 构建器生成九文件业务本体候选。固定样例、真实 Python 引擎和本地假模型已联通；不需要升级平台 Harness，也没有安装独立插件、合并用户 profile 或增加聊天循环。

此结论只覆盖固定合成维修工单文本的任务台账与 C11 子集。没有验证真实模型、embedding、聚类、PDF/OCR 或任意客户材料；不表示独立插件整体兼容或生产启用。任务 03 的持久抽取、材料读取授权与恢复尚未实现。普通 CLI 构建与发行不会安装该探针，当前需维护者显式构建并设置受管目录；仅在 Linux x64 完成验收。

## 固定来源与依赖

| 项目 | 实际值 |
| --- | --- |
| 女娲来源 | `agent-platform-feature-dsh-nvwa/plugins/dsh-nvwa` 目录快照；没有可锁定的上游 Git 提交 |
| 上游包 | `@hdzk/dsh-nuwa`，`0.9.8.4` |
| 归档 | `packages/nuwa-runtime/vendor/nuwa-0.9.8.4.tar.gz`，75 个文件，661130 字节 |
| 归档 SHA-256 | `906576f1d803958c5242b4a36a2a10c0ad9e7cd73b839b638ec5e53b5f66e019` |
| 女娲声明的 Harness | `0.2.2-rc.1` |
| 实测平台官方 Harness | `0.2.2-alpha.2`，随附 Node `24.9.0` |
| Python | 由 `uv` 创建干净环境，固定 `3.12.13`；未复用上游失效 `.venv` |
| 依赖锁 SHA-256 | `43c107acf9fba5f903340ae5ed1277f6803a7f631839fa00c52ea2470474cae5` |
| 固定输入 SHA-256 | `b26958cf3192b26f3d2379b9bda017d7f4d2d1b02e99ceca04d6d0213d7fbd82` |

`source.lock.json` 记录归档及逐文件摘要。归档保留未修改的引擎和设计本体，排除安装器、原始 MCP 服务、用户配置、虚拟环境及生成工作区。构建器先校验归档成员、路径与摘要，再创建新环境，按哈希锁安装二进制依赖，记录实际版本及组件文件摘要。

依赖范围是文本 intake、任务台账和 C11 需要的最小子集：PyYAML `6.0.4`、jsonschema `4.26.0`、attrs `26.1.0`、jsonschema-specifications `2025.9.1`、referencing `0.37.0`、rpds-py `2026.9.1`、typing_extensions `4.16.0`。上游完整 requirements 保留在归档内，未声称已安装或验证完整插件依赖。

## 接入契约

普通任务的现有 MCP 服务新增 `multica_ontology_probe`，提供 `start`、`tasks`、`answer`、`build`、`report`。`start` 需要显式 `synthetic=true`；取卡结果携带引擎任务标识、固定材料和严格回答 schema。宿主模型通过原循环回答，适配层将合成判断写入原始台账，调用原始 `build_transcribe.transcribe(strict_tasks=True)`，再独立检查文件非空与跨面引用。

Go 从可信任务上下文注入工作区与任务身份。运行目录仅取自维护者设置的绝对 `MULTICA_NUWA_DIR`，不会从模型参数、智能体 `custom_env`、PATH 或个人 CLI 配置选择。缺组件、缺 embedding、畸形参数、未知任务卡、冲突回答、无效引用及进程失败分别返回固定诊断；不返回进程 stderr、异常正文或环境内容。预标注仍是原有的单工具提交配置。

每次任务会话使用私有临时目录；调用串行，单次请求限 256 KiB、输出限 2 MiB、执行限 30 秒。任务结束取消子进程并删除目录。Python 只接收最小环境，禁止网络、子进程和越界文件读写。审计钩子是固定可信代码的纵深防护，不是操作系统租户隔离，也不能抵御有权修改受管组件的本机管理员。

设计本体保存在受管组件的 vendor 树；候选业务本体只写入任务临时目录。原始 C11 要求 confirmed 行，适配层使用 `synthetic_host` 明确标记，不能当成人工确认。已替换输出注释中原始引擎默认的签字文案，收据与 manifest 均明确 `human_approval=false`、`production_enabled=false`。未调用 `agent_forge`，不接收实现绑定或执行代码。规则、事件、流程只是声明，没有执行、派发、调度或发布权限。

embedding 没有配置，也没有使用伪向量；非合成启动直接阻断。能力报告说明后续需要受控 embedding 网关及材料文本外发审查。语义任务卡的合成文本会进入已有宿主模型；这次完整验证的模型是本地假服务，不代表已批准外发客户材料。

## 产物证据

[完整合成收据](../../.scratch/business-ontology-training-squad/evidence/01-nuwa-synthetic.json) 保留一次独立受管进程协议采集的九文件内容、字节数、哈希、依赖与能力报告。它使用确定性回答 fixture，没有调用模型 API。官方 Harness 联通验收是另一项测试，使用同一真实组件和同一回答 fixture。

该次采集的 build ID 为 `49befc308bdb2bc5`，回答 1 张语义卡；原始引用检查 errors、warns 均为空，独立校验通过，构建后未闭合任务数为 0。产物包含 1 个维修工单对象及 2 个属性、分配负责人命令、负责人必填规则、分配事件、安排维修场景、维修分派流程、表及成功用例。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| `m1-object-model.yaml` | 1034 | `b3f61442a452c3c5e8a3fc76b6d77da1ffacc836f2e1325d424b4333fae0ffe2` |
| `m2-behavior-model.yaml` | 1081 | `6c498fc14ecb6bd3aab559fc4e815fb56a7d35d7e1a7467e85ecd039093d0f01` |
| `m3-rule-model.yaml` | 779 | `be0e7cf5eeee6f233229f4101280081c48504fe5d426b56b07431902cafbfcae` |
| `me-event-model.yaml` | 709 | `1ed5fa0ce36caf974ce73f46f2164305c3ed3e0c2472c0bae69a08c1cdd16196` |
| `m4-scene-model.yaml` | 823 | `613ee78fcf7627b6ec5f45c26fc39b009715dfc07ddb6312d4792140531307c7` |
| `m6-flow-model.yaml` | 915 | `e51240ed7463beb4ae0a5bd8726bc2046e4365a24ea2add21205856680163dcb` |
| `io-model.yaml` | 790 | `edb264d4fb9efa7a61297579e31acbb43b3625fd5832db4946c2b7319626caab` |
| `cases.yaml` | 744 | `b9deb5f6ee541f57923cdc8d0828fc57f0f290f3a41c498b21e4e3e20a1bab80` |
| `manifest.json` | 24896 | `a31448c940bcfc7d7b79956fb6ddcb70b8a57c94c90cf3bd577141c85673e4d9` |

引擎会写入生成时间等信息，不要求跨会话逐字重现这些文件。固定会话内重复 `build` 和 `report` 返回同一收据；哈希用于标识实际采集内容，不把假模型结果当成真实语义质量证明。

## 检查与审查

- Python 外部进程协议 4 个测试通过，覆盖真实九文件构建、缺 embedding、未知与冲突卡、跨工作区拒绝、任意路径和实现字段拒绝、断裂引用、哈希及重复构建。
- Go 受管进程与任务工具测试通过 `-race`：身份注入、凭据清除、私有目录及清理、组件篡改、输出大小、畸形响应、stderr 脱敏、进程取消及预标注隔离。
- `TestHarnessDistributionNuwaSyntheticOntology` 使用真实官方 SDK、真实女娲组件及本地 Responses 假模型，通过 `-race`。4 次宿主模型请求完成取卡、回答、构建、结束；验证模型实际收到的九文件、已知元素及跨面引用、字节与哈希、版本、缺口和成功终态。没有发现第二套推理循环。
- 全量 `pnpm typecheck --concurrency=2`、`pnpm lint --concurrency=2` 通过，lint 仅有既有警告。首次全量前端测试出现 Vitest worker 超时；core、docs、Harness 与 Nuwa 套件已通过，随后将其余套件限制为 2 个 worker 串行补跑，views 480 文件 / 6005 测试、desktop 60 / 668、web 35 / 279、UI Lab 8 / 46 全部通过。
- `make test` 的旧 PostgreSQL 预检入口因本机 5432 端口占用阻断；改用已有受管环境的 `make env-exec ARGS='-- bash scripts/test-go.sh --race'` 执行完整常规包。daemon、Nuwa 及其他包通过，唯一失败是 `TestWorkspaceDeletionManifestCoversPublicSchema`：测试库已有 13 张本分支迁移以外的历史表未分类，与任务 02 的已知环境问题相同。本次 WeCom 包通过。随后单独执行 `--only agent`，agent 全套通过。测试使用已有 Git 2.50.1；未删除历史表或调整无关代码。
- `git diff --check`、本地文档链接、收据字节与哈希、归档与构建后组件摘要校验均通过。本次不涉及客户端页面或数据表，未重复运行任务 02 的浏览器端到端测试，也未调用真实智能体或模型账号。

按 `/code-review`，由主智能体以 `a17ddb270` 为基点直接审查规范与规格。规范侧修复输出缓冲限制可能被嵌入类型的方法绕过的问题；规格侧修复默认签字注释、补足非合成启动与 `report` 的能力证据，均增加或更新相应边界验证。当前没有未处理的任务 01 审查发现。

复现命令与维护者启用方式见 [组件 README](../../packages/nuwa-runtime/README.md)。默认检查不会调用个人智能体 CLI 或真实模型账号。没有改动数据表、业务材料 API、客户端页面或生产环境。
