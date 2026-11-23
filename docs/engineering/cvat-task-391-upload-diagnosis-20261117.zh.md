# CVAT task 391 上传阻塞排查

核查日期：2026-11-17。对象是“数据与标注工程师”配置中的 `http://172.16.66.109:8080`、CVAT 2.18.0；本机 Forge 标注平台与本次故障无关。凭据只在进程内使用，本文不记录凭据。

## 结论与修复结果

已确认智能体上传脚本的成功判定错误：它要求 `Upload-Multiple` 的响应正文包含 `rq_id`，而该阶段成功响应是 HTTP 200、空正文。`rq_id` 在 `Upload-Finish` 后才返回。因此 task 391 在首批 30 张发送后提前停止，后续批次及收尾都未执行。现已在原 task 391 上完成恢复：核验原暂存 30 张、只补传缺失 56 张、验证全量暂存后 finish，CVAT 导入完成。

恢复证据确认 500 请求重传了已暂存的 `001.jpg`：task backup 在 size=0 时已包含原始 `001.jpg` 至 `030.jpg`，其字节数和 SHA-256 均与本地 YANG-18 原图匹配。CVAT 2.18 上游在上传时批量登记 `ClientFile`，其 `(data, file)` 有唯一约束，因此重复登记很可能触发冲突；未取得服务端异常栈，不能断言具体异常类型。

`size=0`、`jobs=0` 仅表示尚未完成媒体导入，不能证明上传暂存区为空。此前“尚无上传文件”“平台上传服务整体故障”的结论应撤回。

恢复验收：task 391/data 384 导入后 `size=86`、媒体处理状态 `Finished`、job 数 6；86 张文件名、尺寸和哈希均匹配原始 incoming 目录。标签为 562（露铜）与 563（脏污）；jobs 743–748 覆盖 frame 0–85，均为未分配的 `new/annotation`；无标注 shapes/tags/tracks。`Finished` 不是人工审核完成。没有分派、训练、评测或绕过人工审核。

## 后续预标注流程修正

用户要求 AI 预标注后上传 CVAT 供人工审核，审核后由智能体发布数据版本。排查确认，原数据智能体配置将 AI 预标注与纯人工列为可选路线，队长与小队仅要求「数据就绪」；task 391 的原运行只完成下载、建标签/任务和媒体上传步骤，没有执行推理或标注导入。

现已在线更新小队、队长、数据与标注工程师及「标注平台对接」skill，明确默认必须完成 AI 预标注、导入回读、人工审核、回收校验及内部版本发布。人工审核闸门约束正式发布和训练，不禁止此前生成预标注；没有现成匹配检测器时直接使用当前运行的视觉模型，不以缺少检测权重或库作为阻塞，也不交付空任务代替。只对实际读取、权限、细节覆盖或运行预算等限制据实报告。

后续运行又在抽看四张图后因缺本地权重及 `torch/cv2/ultralytics` 停止。运行记录确认实际模型为 `gpt-6-luna`、图片输入可用且读取成功；这些检测依赖不是当前视觉模型的必需条件。11:01 已进一步将四处配置补成明确的当前模型批次执行、逐图状态/框落盘、全量覆盖、裁片坐标回映及断点恢复步骤。没有启动智能体或导入标注，完整操作规则见下述流程文档。

用户随后明确本会话只整理智能体流程，不由维护智能体标注。已停止本地候选处理，没有导入任何标注，也没有启动业务智能体。09:53 回读 task 391 仍为 86 张、零 shapes/tags/tracks。

下一步应由配置后的数据智能体在既有 task 391 完成预标注并交人工审核，不要求人工从零开始。当前没有 CVAT 审核事件自动接入；审核人完成后在对应 Multica 任务评论中通过提及选择器 @数据与标注工程师或 @模型训练小队，智能体再核验、回收并发布已授权的内部版本。完整阶段证据、恢复与验证边界见 [CVAT 智能体数据流程](cvat-agent-workflow.zh.md)。

## 最近成功任务与历史协议对照

用户指出最近一次上传成功的是 task 390。在线回读确认 task 390 名称为 `YANG-13 露铜-脏污 85张 20261116`，`size=85`、data 383、6 个 job、85 个 frame。按文件名集合与 task 391 对照，task 391 唯一多出的文件是 `002.jpg`，与本批 86 张原图相符。task 390 的创建/上传请求原始运行记录未找到，因此不能据它推断具体 HTTP 上传批次；它可作为成功数据集规模和分段结果的对照。

YANG-3 的运行 `01a1a9cf-0a2a-7306-93d9-939fb256554b` 使用同一 CVAT 主机、同一 `/api` 前缀、索引文件字段与分批协议：

| 运行消息 seq | 实际行为与结果 |
| --- | --- |
| 341–342 | task 354 两批上传均返回 200、空正文；首次 finish 使用 form-urlencoded，返回 415；size 仍为 0 |
| 347–348 | 再次上传相同两批均返回 500；改用 multipart finish 后返回 202、`rq_id=create:task-354`；处理结束 size=45 |
| 352–355 | 回读核实 45 个 frame、3 个 job（713、714、715） |

2026-11-17 再次只读核对 task 354：size=45、job 数 3、媒体元数据 frame 数 45。没有改动历史任务。

历史记录说明“重复上传返回 500”可以与“此前文件已暂存、最后能够完成导入”同时成立；它不代表可以忽略任意 500 或无条件发送 finish。

## task 391 的错误链

运行 `01a1e341-4cfb-71f5-a7ea-d97c357e63f1`：

1. seq 214–215 创建 task 391，段大小 15、独立标签；创建响应尚无媒体数据。
2. seq 216 按文件名排序、每批 30 张上传；首批本地文件为 `001.jpg` 至 `030.jpg`。
3. seq 217 的输出为 `batch 1: files=30 exit=0 response= error=`，随后脚本自行报 `upload batch failed; stopping before finalization`。
4. 该批未记录 HTTP 状态码，因此不能声称日志直接证明它是 200；空正文、curl 退出 0、后续数据对象已创建，与历史成功响应及上游实现一致。
5. seq 221–224 反复上传同一 `001.jpg`，返回 500；未执行 finish。seq 219 已记录关联 `data=384`，size=0。
6. 运行 `01a1e6be-e16d-7472-a982-6910833117f7` 又试传同一文件，仍返回 500，request ID 为 `b47894f3-a98e-43d0-9d04-2dbb4b4ddbb1`。

错误判定为：

```python
if r.returncode or '"rq_id"' not in r.stdout:
    raise SystemExit('upload batch failed; stopping before finalization')
```

`curl` 退出 0 也不能单独作为 HTTP 成功的依据。正确实现应独立采集 HTTP 状态：分批要求 200；finish 要求 202 及有效 `rq_id`；之后轮询并核对媒体、文件清单和 job。

此前 HANDOFF 中的运行 `01a1e6c1-9e6b-7a29-8bed-9a875e1be0cd` 是队长的只读汇报运行，并未执行该次上传。

## 本次在线探测

在最初排查阶段，对同一 task 391 做了受控探测，没有创建新 task 或 finish。确认已有暂存后，仅补传原清单缺少的 56 张，并在核实完整暂存后执行一次 finish；未触发智能体或训练。

| 探测 | 结果 |
| --- | --- |
| 初始认证、任务、job 和元数据读取 | 均可用；391 为 size=0、jobs=0、frames=0，data=384 |
| 同一原图单文件 multipart | 500；request ID `483fcfd5-0c7e-496b-8f81-4e225c6ac372` |
| 无文件 `Upload-Start` | 202；不能据此清理或重建既有暂存文件 |
| 初始化后再次单传同一原图 | 500；request ID `8d4ba7a8-6f19-480f-8ba6-eb66f5feb2d2` |
| 合法 multipart、不带文件 | 200、空正文 |
| 非法 image_quality、不带文件 | 400，整数校验错误 |
| 完整原图、非法 image_quality | 400，同样的整数校验错误；大文件 multipart 可解析，不是所有带文件请求均失败 |
| CVAT 健康检查 | 数据库、缓存、磁盘、内存、OPA 均 working；不能据此排除特定文件约束或目录问题 |
| 上传路径 OPTIONS | 500；task 与 meta 的 OPTIONS 为 200，不能直接推断和 POST 有相同异常 |
| task backup 核验初始暂存 | 30 张（001–030），文件大小及 SHA-256 与原图完全一致 |
| 补传缺失文件 | 031–060 共 30 张及余下 26 张，两个请求均 HTTP 200、空响应；request id 分别为 `1ad6f249-8b36-4100-8d41-2a55658afe31`、`5d46fc28-5844-48f6-a67d-9253f67e0e8f` |
| 完整暂存校验 | 刷新 CVAT backup 缓存后核验 86 个文件名、大小和 SHA-256 全部匹配原图 |
| Finish 与异步导入 | HTTP 202，`rq_id=create:task-391`；request 状态 finished，task status Finished |
| 最终回读 | size=86、86 frames、6 jobs；文件尺寸与原图一致，标签和空标注状态符合预期 |

原图 `001.jpg` 为 2,800,097 字节，SHA-256：`378083b57d6877216c12e6f9c5faa814f6c54eaebdd87aa23ee74a8fc98bf2f9`。任务目录有 86 张本批图片；没有使用其他任务的数据。

## 可复用修复规则

1. 先读 task 备份或可靠的暂存清单与每批收据。`size=0` 不能用来判断暂存为空。
2. 对上传的每批：要求 HTTP 200；响应正文允许为空；此阶段不检查 `rq_id`。保存状态、文件名、大小和哈希，curl/HTTP 任一失败或结果不确定时停止并复核，避免盲目重传。
3. 仅补传确认缺失的文件。全部文件暂存校验通过后，使用 multipart 执行一次 `Upload-Finish`，要求 HTTP 202 和非空 `rq_id`。
4. 轮询该 `rq_id` 到 finished，并回读 size、文件名/尺寸、标签和完整 job 列表。
5. 上传完成后继续 AI 预标注生成/导入及回读，再交人工审核；审核通过后回收最新修正、校验并发布。不能将上传完成等同于预标注完成或 `HUMAN_REVIEWED`。

“标注平台对接”智能体技能已更新以上阶段成功条件、逐批收据、暂存恢复与 finish 核验规则，并已通过 API 回读验证；未改技能配置、文件或其他字段。

私有操作收据和逐图哈希位于 `.multica/harness-deploy/cvat-recovery-20261117/`，目录受忽略规则保护，不应提交或公开。

## 上游实现依据

以下为 v2.18.0 上游源码，与在线版本号一致，但未取得部署源码以验证是否有本地修改：

- [UploadMixin](https://github.com/cvat-ai/cvat/blob/v2.18.0/cvat/apps/engine/mixins.py)：`append_files` 返回 HTTP 200、空正文。
- [TaskViewSet](https://github.com/cvat-ai/cvat/blob/v2.18.0/cvat/apps/engine/views.py)：文件上传时先批量登记 `ClientFile`，然后写入文件；finish 才启动媒体导入。
- [ClientFile](https://github.com/cvat-ai/cvat/blob/v2.18.0/cvat/apps/engine/models.py)：`unique_together = ("data", "file")`。
