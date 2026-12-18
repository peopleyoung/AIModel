# 数据处理与模型预标注工具集（Data Processing & Model Pre-annotation Suite）规划设计文档

- **文档状态**：已确认，实施中（Approved — D1=A, D2=A, D3=1G+分片+本地目录, D4=无损正交+亮度/对比度/伽马+N倍硬上限+已审核标注同步, D5=infer-runner+外部HTTP扩展）
- **日期**：2026-12-18
- **关联模块**：`server/pkg/dataprocess/`、`server/pkg/mcptools/`、`server/internal/service/`、`server/internal/handler/`、`server/pkg/agentpolicy/`、`packages/core/`、`packages/views/`、`deploy/harness/`
- **关联文档**：
  - `docs/engineering/builtin-annotation-and-capability-policy-plan.zh.md`
  - `docs/engineering/issue-workflow-and-brand-refactoring-plan.zh.md`
  - `docs/engineering/annotation-preannotation-editing-plan.zh.md`

---

## 1. 背景与已确认设计决策

在内置 2D 标注工作台与共享资产管理闭环之上，业务需要补齐面向视觉数据集的 **5 大核心处理与智能预标注能力**：
1. **数据集合并**（多版本图像与 COCO 标注融合）
2. **数据增强**（正交旋转 / 翻转 / 亮度 / 对比度 / 伽马，支持 N 倍扩充与已审核标注无损同步）
3. **视频抽帧**（支持 1GB 直传、分片断点上传、服务器受控本地目录）
4. **数据清洗去重**（体检 + 损坏/模糊/曝光/精确与相似去重）
5. **模型推理预标注**（自动检索平台内**标签一致且评估指标最优**的模型，或加载用户**指定模型**对标注任务批量推理并写入 `ai_draft` 草稿层）

上述能力既可由「数据与标注工程师 / 数据工程智能体」通过 MCP 工具编排调用，也可由人工在资产详情页与内置标注工作台直接可视化发起。

### 已确认核心决策（D1–D4）与新增确认项（D5）

| 编号 | 决策项 | 状态与结论 |
| --- | --- | --- |
| **D1** | 智能体执行审批模式 | **已确认**：统一走「提案 → 人工在对话/工单确认卡点击确认 → 后台异步执行」；只读探针/体检/模型匹配工具同步即时返回；人工在页面直接发起时跳过提案审批直接进入 `queued` 执行。 |
| **D2** | 数据处理执行位置 | **已确认**：图像处理与 `ffmpeg/ffprobe` 抽帧运行在主 `backend` 容器内的受限并发 Worker 池，共享本地对象存储卷 `backend_assets`。 |
| **D3** | 视频与大文件来源支持 | **已确认**：① Nginx 与后端单请求上限提升至 **1 GiB**；② **支持大文件分片断点上传**（复用现有 `AssetTransferService` 64GiB 分片传输引擎）；③ **支持服务器本地受控目录导入**（`DATA_IMPORT_LOCAL_ROOTS` 白名单 + Go `os.OpenRoot` / 符号链接逃逸防护）。 |
| **D4** | 数据增强算子、倍率与标注支持 | **已确认**：① 算子为 **水平翻转、垂直翻转、正交旋转（90°/180°/270°）、亮度、对比度、伽马**，**不做任意角度旋转**；② 支持 **「扩充 N 倍」（如 2 倍、3 倍）** 语义并设硬上限防止无限制扩充；③ **完整支持对已标注并审核发布（`published + verified + review=approved`）的数据集进行同步无损扩充**。 |
| **D5** | 模型推理运行时部署形态 | **已确认**：采用 **插件化 `InferenceExecutor` 接口**，一期内置轻量独立容器 **`infer-runner`（Python + ONNX Runtime + Ultralytics，CPU 开箱即用、有 GPU 时自动启用 CUDA，只读挂载 `backend_assets`）**，同时支持配置**外部 HTTP 推理端点**（如已有 Triton/自建 GPU 推理服务）。详见 3.5 与 6.3 节。 |

---

## 2. 总体架构与安全边界

### 2.1 分层架构

```
                        ┌──────────────────────────────────────────┐
                        │  AIModel 智能体 (strict_allowlist 模式)    │
                        │  或 人类用户（资产详情页 / 确认卡）          │
                        └────────────────────┬─────────────────────┘
                                             │
                 ┌───────────────────────────┴───────────────────────────┐
                 │ 智能体通道（4 层契约拦截）                               │ 人工通道（JWT / PAT）
                 ▼                                                       ▼
  Daemon RemoteMCPBroker                                    Web UI（资产详情页 / 对话与工单确认卡）
  (工具钉选 / max_calls 配额 / 审计)                                      │
                 │                                                       │
                 ▼                                                       │
  mcp-tools 容器（POST /mcp/data-processing）                             │
  [无状态、纯中文工具元数据、零 DB 依赖]                                     │
                 │  携带 mat_ Task Token                                  │
                 ▼                                                       ▼
  Backend REST API（/api/workspaces/{wsId}/data-jobs & /local-import & /uploads）
  [Layer-4 TaskPolicyGuard：智能体仅可调只读分析/探针、创建提案、查进度；禁止直接 confirm]
                 │
                 ├── 同步只读引擎（探针 / 质量体检 / 合并冲突预检）
                 └── 异步任务表 dataset_processing_job（status: proposed → queued → running → succeeded/failed/cancelled）
                                             │
                                             ▼
                       Backend DataProcessingWorker（限并发 2 槽位）
                       ├── server/pkg/dataprocess（纯 Go 图像引擎 + COCO 同步变换 + ffmpeg 封装）
                       ├── ModelSelector + InferenceExecutor（模型标签匹配 / 评估指标择优 / ONNX·YOLO 推理写 ai_draft）
                       ├── 复用 AssetTransferService / AssetStore（零拷贝复用未改像素收据）
                       ├── 原子写入新 asset_version + asset_lineage(derived_from) 或 annotation_task_item.ai_draft
                       └── WebSocket 推送进度 & 任务完成事件
```

### 2.2 核心安全与不可变不变量

1. **源版本绝对不可变**：4 类处理任务绝不原地覆盖或删除任何已有 `asset_version` 文件；每次成功执行均生成全新的 `asset_version`（默认挂在同一资产下新建版本，或按需新建目标数据集资产），并写入 `asset_relation (kind='derived_from')` 血缘记录。
2. **零拷贝复用与原子发布**：
   - 沿用 `PublishAnnotatedVersion`（`server/internal/handler/annotation.go:1673-1814`）的事务模式：未改动像素的原图直接批量零拷贝复用 `asset_file` 与 `asset_object_receipt`，新生成的图像/标注文件在上传前登记 `asset_cleanup_intent`，事务提交前调用 `CompleteAssetCleanupIntents` 结算并调用 `service.RefreshAssetManifest` 计算确定性清单摘要。
3. **4 层能力契约防越权**：
   - `strict_allowlist` 智能体只能调用 `GET/POST` 只读预检接口与 `POST .../propose`、`GET .../jobs`，**无权调用 `POST .../confirm`**（必须由人类成员在确认卡确认）；
   - 单次任务调用配额（`max_calls`）、输出规模硬上限（帧数、扩充倍数、总图数、总字节数）均在服务端强制校验，不信任模型入参。
4. **本地目录读取防穿越**：
   - 仅当服务端显式配置 `DATA_IMPORT_LOCAL_ROOTS`（逗号分隔的绝对路径白名单，例如 `/data/imports`）时开启服务器本地目录浏览与引用；
   - 使用 Go 1.26 `os.OpenRoot` + `filepath.EvalSymlinks` 双重校验，拒绝 `..`、绝对路径逃逸、跨出白名单的符号链接以及设备/管道等非常规文件。
   - 仅允许 **工作空间 `owner` / `admin` 或显式授权成员** 触发服务器本地目录扫描与导入，且智能体只能通过已授权的只读列出/探针接口引用白名单内路径，不能探测宿主机任意目录。

---

## 3. 四大核心处理能力详细设计

### 3.1 数据集合并（`merge`）

#### 功能规格
- **输入**：`sources`（2～20 个源数据集版本，每项含 `asset_id`、`version_id`、可选 `alias` 路径前缀），以及：
  - `dedup_by_sha256`（默认 `true`）：跨源完全相同图片自动去重；
  - `path_conflict_strategy`：`prefix_with_alias`（默认，冲突或全部加 `<alias>/` 前缀）或 `rename_suffix`（自动追加 `_2`、`_3`）；
  - `label_merge_strategy`：
    - `by_name`（默认）：按类别 `name`（去首尾空白）自动合并为同一 `category_id`；
    - `mapping`：按显式映射表 `label_mapping: { "源类名": "目标类名" }` 归并或重命名；
    - `keep_separate`：保留为 `<alias>_<name>` 防止语义混淆；
  - `target_asset_id`（可选，为空则新建数据集资产）与 `suggested_version_label`。
- **标注同步融合（COCO-aware）**：
  - 自动探测各源版本是否包含 `annotations/coco.json`（及 `masks/*.png`）；
  - 统一重新分配全局递增 `image.id` 与 `annotation.id`，更新 `image.file_name` 为最终合并后的相对路径；
  - 若 `dedup_by_sha256=true` 且同一图像在多个源均存在标注，默认保留**首个包含标注的源**（或按 `duplicate_annotation_policy: keep_first | union` 可选），并在 `MERGE_REPORT.json` 记录去重与冲突明细；
  - 源中无标注但其他源有标注时，将其纳入 `coco.json` 的 `images` 列表（0 个 annotations，作为无缺陷/待标样本保留）并在报告中标明 `unannotated_sources`。
- **零拷贝与血缘**：所有保留原图及未改动掩码 PNG 零拷贝复用 `asset_object_receipt`；在 `asset_relation` 中为每一个源版本写入一条 `derived_from` 血缘边。
- **预检接口（`data_preview_merge`）**：只读返回各源图数、预计合并后图数、路径冲突数、SHA-256 跨源重复数、类别交并集预览，供智能体与人工在提案前核对。

---

### 3.2 数据增强（`augment` — 正交旋转 / 翻转 / 亮度 / 对比度 / 伽马）

#### 支持算子（Pure Go 实现，零 CGO/Python 依赖）

| 算子 `op` | 类型 | 参数范围 | 像素变换 | 标注同步变换（`bbox` / `polygon` / `mask`） |
| --- | --- | --- | --- | --- |
| `horizontal_flip` | 几何 | 无 | 左右镜像 | `x' = W - (x + w)`；多边形 `x' = W - x`；掩码水平翻转（100% 无损） |
| `vertical_flip` | 几何 | 无 | 上下镜像 | `y' = H - (y + h)`；多边形 `y' = H - y`；掩码垂直翻转（100% 无损） |
| `rotate_90` | 几何 | 顺时针 90° | `(x, y) → (H-1-y, x)`，新尺寸 `(H, W)` | `bbox': [H - (y+h), x, h, w]`；多边形 `(x', y') = (H - y, x)`；掩码转置翻转（100% 无损） |
| `rotate_180` | 几何 | 180° | `(x, y) → (W-1-x, H-1-y)`，尺寸不变 | `bbox': [W - (x+w), H - (y+h), w, h]`；多边形 `(W - x, H - y)`；掩码 180° 翻转（100% 无损） |
| `rotate_270` | 几何 | 顺时针 270° | `(x, y) → (y, W-1-x)`，新尺寸 `(H, W)` | `bbox': [y, W - (x+w), h, w]`；多边形 `(y, W - x)`；掩码逆转置（100% 无损） |
| `brightness` | 光度 | `factor ∈ [0.4, 1.8]`（默认随机范围 `[0.75, 1.25]`） | 线性亮度缩放并裁剪 `[0, 255]` | 尺寸与坐标完全不变，直接复制 |
| `contrast` | 光度 | `factor ∈ [0.4, 1.8]`（默认随机范围 `[0.75, 1.25]`） | 围绕均值 128 做对比度拉伸 | 尺寸与坐标完全不变，直接复制 |
| `gamma` | 光度 | `gamma ∈ [0.4, 2.5]`（默认随机范围 `[0.7, 1.5]`） | LUT 查找表 `255 * (v/255)^gamma`（极快） | 尺寸与坐标完全不变，直接复制 |

> **不做任意角度旋转的工程收益**：上述 8 个算子全部具有**精确闭式解**，不存在黑边填充污染工业缺陷纹理的问题，也不存在斜旋转后矩形框膨胀失真或边界裁切丢框的风险。

#### 「扩充 N 倍」语义与防无限扩充硬护栏

用户常以「**帮我把这个数据集扩充 2 倍 / 3 倍**」的方式向智能体下达指令，系统统一使用清晰、无歧义的倍率模型：

- **`multiplier`**（整数或一位小数，默认 `2`，**硬上限 `10`**, 最小 `1.1`）：表示**输出总样本数 / 源样本数**的目标倍数。
  - 当 `include_originals = true`（默认）：
    - 例：源图 100 张，`multiplier = 3` → 保留全部 100 张原图（零拷贝复用）+ 每张原图生成 **2 张** 增强图 = 总计 **300 张**（精确 3 倍）。
    - 若 `multiplier` 为非整数（如 `1.5`）：`target_total = round(N * 1.5) = 150`，额外生成 50 张增强图，按确定性种子 `seed` 均匀覆盖源图（尽量保证各类别均衡采样）。
  - 当 `include_originals = false`（仅输出增强样本）：
    - 每张源图按 `multiplier` 生成对应份数增强图（上限同样受硬护栏约束）。
- **增强组合采样策略**：
  - 用户/智能体指定允许启用的算子池 `ops`（默认全部启用的安全子集，如 `["horizontal_flip", "vertical_flip", "rotate_90", "rotate_180", "rotate_270", "brightness", "contrast", "gamma"]`，也支持按工业场景关闭不合理的算子如关闭 `vertical_flip`）；
  - 为每张源图抽取 `k` 组**互不重复的确定性算子组合**（基于 `seed + source_sha256 + variant_index`）：每次组合最多叠加「1 个几何变换（含恒等）+ 0~2 个光度变换」，确保同一原图的多个增强副本不会重复生成完全一样的图；
  - 若源图仅启用了少量离散算子（例如只勾选了 `horizontal_flip` 且未启用光度算子），有效不重复组合数不足以满足请求倍数时，预检与参数校验会**明确报错/告警**并告知当前算子池最大有效无重复倍数，避免产出大量重复图。
- **硬安全上限（服务端强制，不可绕过）**：
  - 单次任务 `multiplier <= 10`；
  - 单次任务输出总图片数 `max_output_images <= 20,000`（可由环境变量 `DATA_PROCESS_MAX_OUTPUT_IMAGES` 调优，默认 20,000）；
  - 单次任务预估新增存储占用不超过工作空间剩余配额且单任务不超过 `10 GiB`；
  - 超出任一上限时，在 `propose` 和 `confirm` 两阶段均直接返回 `400/409` 并提示拆批或降低倍数。

#### 对「已标注且审核发布」数据集的完整支持
当源版本为已审核发布数据集（`publication_status = "published"`, `verification_status = "verified"`, `review_status = "approved"` 且含 `annotations/coco.json`）时：
1. **完整标注同步**：
   - 解析源版本 `annotations/coco.json`；
   - 对每一张增强副本，按实际应用的算子序列同步变换其下所有 `bbox`、`polygons`、`coco_rle` 掩码，以及 `masks/*.png` 索引掩码图；
   - 若 `include_originals = true`，原图及其原标注零拷贝复用并保留原有 `origin` 标记；增强副本在 `coco.json` 中写入 `origin: "augmented"` 及 `source_image_id` 追溯字段。
2. **版本状态与可训练性**：
   - 生成的新版本自动执行 `RefreshAssetManifest` 校验清单摘要，**自动发布为 `published + verified`**；
   - 因为仅执行了无损正交几何与光度确定性变换、且源版本已经人工审核通过，新版本的 `review_status` 默认**继承源版本的 `approved` 状态**（同时支持 `require_re_review: true` 参数将其置为 `pending` 供人工复检），并在 `AUGMENTATION_MANIFEST.json` 与 `REVIEW_RECEIPT.json` 中记录 `inherited_review_from_version_id`、`seed` 与每张图的精确变换参数——**产物可直接进入下游训练与多格式导出（COCO / VOC / YOLO / YOLO-Seg）**。

---

### 3.3 视频抽帧（`extract_frames`）与 1GB / 分片 / 本地目录接入

#### 三种视频来源统一抽象（`VideoSource`）

| 来源类型 `source_type` | 适用场景 | 接入方式与大小上限 |
| --- | --- | --- |
| `attachment` | 在对话或工单中直接上传的视频文件（`.mp4/.mov/.avi/.mkv/.webm`） | 将 `deploy/harness/nginx.conf` 的 `client_max_body_size` 与后端附件上传上限从 `300m` 提升至 **`1g`**（`1 GiB`）；流式落盘至附件存储，不再整包读入内存 |
| `asset_file`（含**大文件分片上传**） | 超大视频（>100MB～数 GB）或弱网环境需要断点续传 | **直接复用现有 `AssetTransferService` 分片传输协议**（支持最大 64 GiB、4 并发分片、每片 SHA-256 校验、24h 断点续传租约）；前端在「从视频抽帧新建数据集」弹窗内提供分片上传进度条与暂停/续传，上传完成封板后以 `{ asset_id, version_id, file_id }` 作为抽帧源 |
| `local_path`（**服务器本地目录**） | 产线机台/NAS 已挂载到服务器本地目录的批量视频或大视频文件 | 服务端通过环境变量 `DATA_IMPORT_LOCAL_ROOTS`（如 `/data/imports`，容器内 `:ro` 只读挂载）声明允许访问的根目录；提供只读目录列举 API（`GET /api/workspaces/{wsId}/data-sources/local-entries`）与基于 `os.OpenRoot` 的防穿越读取；支持**单视频路径**或**目录批量视频**抽帧 |

> **特别优化（杜绝大文件 OOM）**：现有 `asset_zip_import.go` 是 `io.ReadAll` 读入内存，视频抽帧**严禁**整文件读入内存——对于 `attachment` / `asset_file` 直接按对象存储本地路径或流式写入临时文件传给 `ffmpeg`；对于 `local_path` 直接以只读路径传给 `ffmpeg`（零额外拷贝）。

#### 两步式抽帧工作流
1. **视频探针（`data_probe_video`，只读，秒级返回）**：
   - 调用 `ffprobe -v error -print_format json -show_format -show_streams <path>`；
   - 返回时长 `duration_sec`、原始帧率 `fps`、宽高 `width × height`、视频编码 `codec`、总帧数 `estimated_total_frames`、文件大小 `size_bytes`，以及根据入参估算的 `estimated_output_frames` 与 `estimated_storage_bytes`。
2. **抽帧执行（`data_propose_extract_frames`）**：
   - **抽取模式（5 选 1）**：
     - `fps`：按固定每秒帧率抽取（如 `fps: 1.0` 或 `0.5`）；
     - `interval_sec`：每隔 `N` 秒抽 1 帧；
     - `interval_frames`：每隔 `N` 帧抽 1 帧；
     - `uniform_count`：在时间区间内均匀抽取 `N` 张；
     - `scene_change`：基于 `ffmpeg` 场景变化滤镜 `select='gt(scene,T)'`（阈值 `T ∈ [0.1, 0.9]`，默认 `0.3`）抽关键帧，特别适合监控/产线长视频去静态冗余；
   - **裁剪与输出选项**：
     - `start_sec` / `end_sec`：可选时间段裁剪；
     - `output_format`：`jpg`（默认，质量 `jpeg_quality: 1-100`，默认 `92`）或 `png`；
     - `max_side`：可选最长边等比缩放（如 `1920`），不传则保留原分辨率；
     - `max_frames`：硬上限（默认 `2000`，系统绝对上限 `10000`）；
     - `dedup_adjacent`（可选，默认 `false`）：抽帧后顺带按相邻帧 dHash 距离过滤静止画面重复帧；
   - **输出产物**：
     - 生成命名规范的帧图 `<video_stem>/frame_000001_t000001.500s.jpg`（含序号与毫秒级时间戳，便于回溯视频时间点）；
     - 自动校验图片尺寸、SHA-256、写入新数据集版本并自动发布为 `published + verified`（可直接创建 2D 标注任务）；
     - 附带 `EXTRACTION_MANIFEST.json`（源视频摘要、抽帧参数、每帧对应时间戳）。

---

### 3.4 数据清洗与去重（`clean`）

#### 两步式工作流：先体检，后清洗
1. **只读质量与重复度体检（`data_analyze_dataset`）**：
   - 流式并发扫描源数据集版本的所有图像（内存复用固定 worker buffer，不缓存全量像素）：
     - **损坏/不可解码检测**：头部校验 + 完整解码检测截断/坏块/伪后缀；
     - **尺寸与长宽比检测**：低于 `min_width` / `min_height`（默认 `32px`）或极端长宽比（如 `> 10:1`）；
     - **模糊度检测**：将缩略灰度图计算 **Laplacian 响应方差**，低于 `blur_threshold`（默认 `40.0`，可调）标记为模糊图，并返回方差分布分位数（P10/P25/P50）辅助调参；
     - **过暗/过曝检测**：灰度均值 `< dark_threshold`（默认 `15`）或 `> bright_threshold`（默认 `240`）；
     - **精确重复检测**：按图像 `sha256` 分组（直接复用 `asset_file.sha256`，零解码开销）；
     - **相似重复检测（Near-Dedup）**：计算 **64-bit dHash（9×8 缩略灰度水平梯度哈希）**，采用汉明距离阈值 `dhash_max_distance`（默认 `5`，范围 `0~16`）做并查集聚类；对于超万张数据集通过 4×16-bit 分段倒排桶加速，确保秒级完成；
     - **标注一致性检测**（若含 `coco.json`）：孤立图片引用、无效/零面积框、越界坐标、空标注统计；
   - 返回结构化报告摘要 + 每类问题的代表样本路径（最多返回前 20 组示例，控制 Token 体积）。
2. **清洗执行（`data_propose_clean`）**：
   - 按勾选的清洗规则独立开关组合执行：
     - `remove_corrupt`（默认 `true`）
     - `remove_small`（`min_width` / `min_height`）
     - `remove_blurry`（`blur_threshold`）
     - `remove_exposure_outliers`（`dark_threshold` / `bright_threshold`）
     - `dedup_exact`（默认 `true`，精确去重）
     - `dedup_near`（默认 `false`，需显式开启并给 `dhash_max_distance`）
     - `dedup_keep_policy`：`highest_resolution`（默认，优先保留分辨率最高/已有标注的图）或 `first`；
     - `fix_or_drop_invalid_annotations`（默认 `true`：自动剔除被删除图像对应的标注，并可裁剪/丢弃非法框）；
   - 保留的图像全部**零拷贝复用**原 `asset_object_receipt`；
   - 同步输出更新后的 `annotations/coco.json` 与 `CLEANING_REPORT.json`（完整记录每张剔除图片的原因分类与保留映射）。

---

### 3.5 模型推理预标注（`model_preannotate` — 自动择优匹配 / 指定模型推理）

当前内置标注工作台的预标注只能由大语言模型逐张调用 `annotation_read_image` + `annotation_save_ai_draft` 完成，速度慢且工业小目标定位精度不如专用视觉模型。本节基于平台已有的 **模型资产目录（`asset.kind = 'model'`、`asset_version.metadata.classes`、`asset_version.metadata.metrics`）** 与 **模型评估表（`asset_evaluation`）**，补齐专用视觉模型批量推理预标注能力。

#### 1. 模型来源与两种选择模式（`selection_mode`）

| 模式 | 入参 | 选择策略 |
| --- | --- | --- |
| `best_matching`（默认，自动择优） | `task_id`、可选 `metric_key`、`allow_superset`（默认 `true`） | 在当前工作空间所有未归档、`kind='model'`、`publication_status='published'`、`verification_status='verified'` 且包含 `role='weights'` 文件的模型版本中，筛选**标签一致且形态兼容**的候选，按**评估结果最优**自动选出 Top-1 模型版本 |
| `explicit`（指定模型） | `task_id`、`model_asset_id`、可选 `model_version_id`（不传则取该模型资产下已发布已校验的评估最优/最新版本）、可选 `label_mapping` | 加载指定模型版本，仍强制校验其权重可用性与标签映射合法性（防止完全无关模型乱打标签；若仅部分覆盖需显式传 `allow_partial_labels: true`） |

#### 2. 标签一致性与形态兼容性判定算法（`ModelSelector`）

1. **提取任务标签与形态**：
   - 从 `annotation_task.spec.labels` 提取目标标签集合 `T = [{id, name}, ...]`；
   - 从 `annotation_task.spec.geometry_types` 提取目标几何形态（`bbox` / `polygon` / `mask`）。
2. **提取候选模型标签集 `M`**：
   - 优先读取 `asset_version.metadata.classes`（平台已有字段，`server/internal/service/asset.go:44`）；
   - 若该字段为空，兜底解析模型版本中可选的 `labels.json` / `classes.txt` 文件。
3. **标签标准化对齐与分级**：
   - 对标签名做 `strings.TrimSpace` + 小写归一化，允许同时匹配任务标签的 `id` 或 `name`（以及用户可选提供的显式映射 `label_mapping: { "模型类名": "任务label_id" }`）：
   - **等级 1 — 精确一致（`exact`）**：归一化后模型标签集与任务标签集完全一一对应（`|M| == |T|` 且每个任务标签均有唯一映射）→ **最高优先级**；
   - **等级 2 — 超集覆盖（`superset`）**：模型标签集完全覆盖任务标签集（`T ⊂ M`，且 `allow_superset = true`）→ 推理输出自动过滤，**仅保留命中 `T` 的预测框/掩码**，并在预检及报告中明确提示已过滤的多余类别；
   - **淘汰**：未能覆盖全部任务标签的模型默认不入选 `best_matching`（在 `annotation_find_matching_models` 的候选诊断中列出缺失标签供用户知情）。
4. **几何形态匹配**：
   - 仅当 `model_version.metadata.task_type` 与任务目标兼容时入选：
     - 任务需 `bbox` → 兼容 `detection` / `object_detection` / `bbox` / `instance_segmentation`（分割模型可导出外接框）；
     - 任务需 `polygon` 或 `mask` → 兼容 `instance_segmentation` / `segmentation` / `mask`（分割掩码自动转为 `coco_rle` 或经现有 `binaryMaskToPolygon` 提取轮廓）。

#### 3. 评估指标最优排序规则（完全复用平台 `asset_evaluation` + `metadata.metrics`）

- **评估指标聚合**：对每个候选 `model_version_id`，按以下优先级获取评估指标：
  1. `asset_evaluation` 表中该 `model_version_id` 最新一条评估记录的 `metrics` JSONB（记录来源、数据集版本、split 与 protocol，可追溯）；
  2. 若 `asset_evaluation` 无记录（如手工上传登记的模型），回退使用 `asset_version.metadata.metrics`。
- **主评指标确定与回退链**：
  - 若调用方显式传 `metric_key`（如 `mAP50`、`f1`），优先按该指标降序；
  - 否则按任务形态使用默认主评指标回退链：
    - 检测（`bbox`）：`mAP50_95` → `map50_95` → `mAP50` → `map50` → `f1` → `precision` → `accuracy`；
    - 分割（`mask` / `polygon`）：`mask_mAP50_95` → `mask_mAP50` → `miou` → `mIoU` → `mAP50_95` → `mAP50` → `f1`。
- **确定性排序与平局破平**：
  1. 标签匹配等级：`exact` 优先于 `superset`；
  2. 是否拥有有效主评指标：有指标优先于无指标；
  3. 主评指标数值降序（**仅当使用同一主评指标时按数值直接比较**，避免把 `mAP50` 与 `mAP50_95` 混比；若不同候选指标键不同，按回退链优先级高的指标类别优先，并在返回结果中透明标注每项所用 `metric_key`）；
  4. `review_status = 'approved'` 优先；
  5. 最新 `published_at` 降序。
- **可审计选型报告**：输出 `ModelSelectionReport`（含入选模型版本、匹配模式、所用指标键与得分、标签映射表、Top-5 候选对比与被过滤原因），写入 `dataset_processing_job.report` 与每张图的 `ai_draft_meta`。

#### 4. 推理执行协议与人机隔离保护

- **统一 `InferenceExecutor` 接口**（对齐现有 `server/internal/trainingexec/executor.go` 的契约化思想，但不向执行器泄露平台数据库或用户凭据）：
  - 输入：只读权重文件路径（`weights_path` + `format`/`framework` + `classes`）、待推理图像路径批次（`batch_size` 可配，默认 8）、`conf_threshold`（默认 `0.25`）、`iou_threshold`（默认 `0.45`）、`max_detections_per_image`（默认 `200`）、`output_geometry`（`bbox` / `polygon` / `mask`）；
  - 输出：每张图对应的标准化预测列表 `[{ class_index, class_name, score, bbox?, polygons?, mask_rle? }]`。
- **支持 3 种可切换后端 Adapter**：
  1. **`infer-runner` 内置轻量 HTTP 侧车（推荐默认）**：基于 Python `onnxruntime` + `ultralytics`（支持 `.onnx` 与 Ultralytics YOLO `.pt` 检测/分割权重；无 GPU 时自动走 CPU，有 GPU 时自动切换 CUDA），只读挂载 `backend_assets` 卷，容器内无外网写权限、无 DB 权限；
  2. **外部 HTTP 推理端点**：对接团队已有 Triton / TensorRT / 独立 GPU 推理机，受 SSRF 白名单与共享密钥校验保护；
  3. **命令式本地执行器**：按可执行文件 SHA-256 校验调用（复用 `trainingexec.Command` 安全模型）。
- **人机隔离与增量保护（严格遵守 `forbid_human_mark_overwrite`）**：
  - 推理结果经后端 `annotation.ValidateMarks` 校验后，**仅写入 `annotation_task_item.ai_draft` 与 `ai_draft_meta`**，绝不修改 `marks` 或改变已人工标注/已审核条目的 `status`；
  - 默认仅推理 `marks` 为空且 `ai_draft` 为空的图片；可选 `overwrite_existing_ai_draft: true` 仅覆盖旧 AI 草稿（仍强制跳过已人工标注或 `approved`/`submitted` 的图片）；
  - 推理完成后，标注员打开内置标注工作台即可通过已上线的 **直接点击/拖拽/8 手柄缩放/逐条采纳忽略/一键改类** 体验快速精修，并自动记录 `ai_accepted` / `ai_modified` 来源审计指标。

---

## 4. 数据库与迁移设计

遵循 `AGENTS.md` 规范：**不添加外键与级联约束**；**每个索引以独立的单语句 `CREATE [UNIQUE] INDEX CONCURRENTLY` 迁移文件创建**。当前最新迁移号为 `694`，本方案使用 `695`–`699`（单表统一承载 5 类异步任务，含 `model_preannotate`，无需额外建表）：

### 4.1 主表 `dataset_processing_job`（迁移 `695`）

```sql
CREATE TABLE dataset_processing_job (
    id                      UUID PRIMARY KEY,
    workspace_id            UUID NOT NULL,
    project_id              UUID,
    chat_session_id         UUID,
    issue_id                UUID,
    job_type                TEXT NOT NULL,          -- 'merge' | 'augment' | 'extract_frames' | 'clean' | 'model_preannotate'
    status                  TEXT NOT NULL,          -- 'proposed' | 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'dismissed'
    title                   TEXT NOT NULL,
    source_refs             JSONB NOT NULL DEFAULT '[]'::jsonb,
    params                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    preview_summary         JSONB NOT NULL DEFAULT '{}'::jsonb,
    target_asset_id         UUID,
    target_annotation_task_id UUID,                 -- 仅 model_preannotate 任务使用：目标标注任务 UUID
    suggested_name          TEXT NOT NULL DEFAULT '',
    suggested_version_label TEXT NOT NULL DEFAULT '',
    result_asset_id         UUID,
    result_version_id       UUID,
    progress_current        INTEGER NOT NULL DEFAULT 0,
    progress_total          INTEGER NOT NULL DEFAULT 0,
    progress_stage          TEXT NOT NULL DEFAULT '',
    report                  JSONB NOT NULL DEFAULT '{}'::jsonb,
    error_message           TEXT NOT NULL DEFAULT '',
    operation_id            TEXT,                   -- 可选幂等键，防止智能体重试产生重复提案
    created_by              UUID NOT NULL,
    created_by_type         TEXT NOT NULL,          -- 'member' | 'agent'
    confirmed_by            UUID,
    confirmed_at            TIMESTAMPTZ,
    started_at              TIMESTAMPTZ,
    finished_at             TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

### 4.2 独立并发索引迁移（`696`–`699`）
- `696_dataset_processing_job_ws_created_idx.up.sql`：`(workspace_id, created_at DESC, id DESC)` — 列表查询
- `697_dataset_processing_job_chat_issue_idx.up.sql`：`(workspace_id, chat_session_id, issue_id, status)` — 对话/工单确认卡查询
- `698_dataset_processing_job_status_queue_idx.up.sql`：`(status, created_at ASC) WHERE status IN ('queued', 'running')` — Worker 启动恢复与队列认领
- `699_dataset_processing_job_operation_uidx.up.sql`：`UNIQUE (workspace_id, operation_id) WHERE operation_id IS NOT NULL AND operation_id <> ''` — 提案幂等防重

---

## 5. REST API 与 MCP 工具契约

### 5.1 Backend REST API

| 路由 | 方法 | 权限与 Layer-4 策略说明 | 用途 |
| --- | --- | --- | --- |
| `/api/workspaces/{wsId}/data-sources/local-entries` | `GET` | 成员（受限白名单根目录）；`strict_allowlist` 按策略只读放行 | 浏览服务器白名单目录下的视频/图片子目录与文件元信息 |
| `/api/workspaces/{wsId}/data-jobs/probe-video` | `POST` | 成员 + 策略白名单智能体（只读） | 视频探针（支持 `attachment` / `asset_file` / `local_path`） |
| `/api/workspaces/{wsId}/data-jobs/analyze` | `POST` | 成员 + 策略白名单智能体（只读） | 数据集质量与重复度体检 |
| `/api/workspaces/{wsId}/data-jobs/preview-merge` | `POST` | 成员 + 策略白名单智能体（只读） | 多数据集版本合并预检 |
| `/api/workspaces/{wsId}/annotations/tasks/{taskId}/matching-models` | `GET` | 成员 + 策略白名单智能体（只读） | 检索平台内与当前标注任务标签一致且评估最优的候选模型清单（含指标对比与标签映射） |
| `/api/workspaces/{wsId}/data-jobs/propose` | `POST` | 成员 + 策略白名单智能体（创建 `proposed` 提案；人工可带 `auto_confirm: true` 直接入队） | 发起合并 / 增强 / 抽帧 / 清洗 / 模型推理预标注提案 |
| `/api/workspaces/{wsId}/data-jobs` | `GET` | 成员 + 策略白名单智能体（只读） | 按 `chat_session_id` / `issue_id` / `job_type` / `status` / `asset_id` 查询任务列表 |
| `/api/workspaces/{wsId}/data-jobs/{jobId}` | `GET` | 成员 + 策略白名单智能体（只读） | 查询单个任务详情、实时进度与报告 |
| `/api/workspaces/{wsId}/data-jobs/{jobId}/confirm` | `POST` | **仅人类成员（`strict_allowlist` 禁止）** | 确认提案并投入后台 Worker 队列 |
| `/api/workspaces/{wsId}/data-jobs/{jobId}/dismiss` | `POST` | **仅人类成员（`strict_allowlist` 禁止）** | 忽略/拒绝提案 |
| `/api/workspaces/{wsId}/data-jobs/{jobId}/cancel` | `POST` | **仅人类成员（`strict_allowlist` 禁止）** | 取消排队中或运行中的任务（触发 context cancel 并清理临时文件） |

> **分片上传复用**：大文件视频分片上传直接复用已有的 `/api/workspaces/{wsId}/assets/{assetId}/versions/{versionId}/files/...` 与 `AssetTransferService`（`ReserveAssetUpload` → `Initialize` → `PutPart` → `Seal`），后端零重复开发分片状态机。

### 5.2 MCP 套件定义（`POST /mcp/data-processing`）

在 `server/pkg/mcptools/` 新增 `data_processing.go`，提供 **10 个全中文、无 `multica_` 前缀的工具**：

| 工具名 | 只读/提案 | 功能说明 | 建议单任务 `max_calls` |
| --- | --- | --- | --- |
| `data_list_local_sources` | 只读 | 列举服务器受控导入目录中的视频文件或图像文件夹 | 30 |
| `data_probe_video` | 只读 | 解析视频（附件、资产大文件或服务器本地路径）元信息并估算抽帧数 | 50 |
| `data_analyze_dataset` | 只读 | 扫描数据集损坏图、模糊图、过暗/过曝、SHA-256 精确重复、dHash 相似重复与标注异常 | 30 |
| `data_preview_merge` | 只读 | 预检多数据集版本合并后的图数、路径冲突、跨源重复与类别映射 | 30 |
| `data_propose_merge` | 提案写 | 发起数据集合并提案（含 COCO 标注融合与类别对齐策略） | 10 |
| `data_propose_augment` | 提案写 | 发起数据增强提案（正交旋转/翻转/亮度/对比度/伽马、支持扩充 N 倍、同步变换已审核标注） | 10 |
| `data_propose_extract_frames` | 提案写 | 发起视频抽帧提案（支持附件/分片上传资产/本地路径，支持 FPS/间隔/均匀/场景切换） | 10 |
| `data_propose_clean` | 提案写 | 发起数据清洗与去重提案（同步过滤标注并产出清洗报告） | 10 |
| `data_get_job` | 只读 | 查询数据处理或模型预标注任务状态、进度、报告摘要与产物链接 | 100 |
| `data_list_jobs` | 只读 | 列出当前工作空间或关联工单/会话的数据处理与预标注任务 | 50 |

### 5.3 标注套件新增工具（`POST /mcp/annotation`）

为贴合标注闭环并便于现有「数据与标注工程师」直接勾选使用，在 `/mcp/annotation` 套件新增 **2 个模型预标注工具**：

| 工具名 | 只读/提案 | 功能说明 | 建议单任务 `max_calls` |
| --- | --- | --- | --- |
| `annotation_find_matching_models` | 只读 | 按指定标注任务的标签与几何类型，检索平台内标签一致（精确匹配或超集覆盖）的已发布模型，按评估指标从高到低返回推荐模型、得分与标签映射 | 30 |
| `annotation_propose_model_preannotate` | 提案写 | 为标注任务发起模型推理预标注提案：支持 `selection_mode: "best_matching"`（自动加载平台标签一致且评估最优模型）或 `"explicit"`（加载指定 `model_asset_id / model_version_id`），支持置信度/IoU 阈值与覆盖选项；确认后批量写入 `ai_draft`（绝不覆盖人工标注） | 10 |

---

## 6. 后端 Worker 与容器部署改造

### 6.1 后台执行池（`server/internal/service/data_processing.go`）
- **并发与内存护栏**：
  - 固定 **2 个重型任务 Worker 槽位**（环境变量 `DATA_PROCESS_WORKERS`，默认 `2`），单任务内部图像编解码并发度 `min(4, runtime.NumCPU())`，避免并发处理打满主 `backend` 容器的 `2 CPU / 2GB RAM` 限额；
  - 进程重启恢复：服务启动时将遗留 `status='running'` 的孤儿任务标记为 `failed`（附提示“服务重启中断，可重新发起”），并继续拉取 `status='queued'` 任务。
- **取消与实时进度**：
  - 每个运行中任务绑定 `context.WithCancel`，收到 `cancel` 请求立即中止 Go 循环或向 `ffmpeg` 子进程发送 SIGKILL，并清理临时目录 `/tmp/dataprocess-<jobId>`；
  - 每处理 10 张图（或至少每 1 秒）更新一次 `progress_current / progress_total / progress_stage` 并通过现有 WebSocket 广播 `data_job:updated` 事件，前端实时刷新进度条。

### 6.2 容器与配置变更（`deploy/harness/`）
1. **`deploy/harness/nginx.conf`**：`client_max_body_size` 从 `300m` 提升至 `1g`。
2. **后端附件上传上限**：同步提升单附件允许上限至 `1 GiB`（视频类型允许 `.mp4/.mov/.avi/.mkv/.webm`，流式写入存储不占用整文件堆内存）。
3. **Backend 镜像（`ffmpeg`）**：在 `backend` Dockerfile 的 `apt-get install` 中增加 `ffmpeg`（附带 `ffprobe`，Debian bookworm-slim 官方源约 +70MB），`mcp-tools` 容器保持 22MB 极简不变。
4. **受控本地目录挂载（`deploy/harness/compose.yml`）**：
   - 支持通过可选环境变量 `DATA_IMPORT_LOCAL_ROOTS`（如 `/app/data/local-imports`）与只读宿主机卷挂载 `${DATA_IMPORT_HOST_DIR:-./.multica/local-imports}:/app/data/local-imports:ro`，开箱即用且不暴露宿主机其它目录。
5. **共享 MCP 服务器注册**：
   - 将 `数据处理工具集`（`http://mcp-tools:8090/mcp/data-processing`）纳入默认共享 MCP 工具目录；
   - 更新 `/mcp/annotation` 暴露新增的 `annotation_find_matching_models` 与 `annotation_propose_model_preannotate` 工具，并在工作区 MCP 服务器页面刷新工具清单即可按智能体勾选钉选。

### 6.3 模型推理侧车 `infer-runner`（D5 推荐形态）
- **独立轻量容器**（`deploy/harness/compose.yml` 新增 `infer-runner` 服务，仅对内网 `backend` 可达，不暴露宿主机端口）：
  - 基于 `python:3.12-slim-bookworm`（宿主机本地已有基础镜像 `313cf8f190a1`，无需外网重复拉取），预装 `onnxruntime` + `ultralytics`（或按需拆分为纯 ONNX 极简版 / 完整 YOLO+ONNX 版）+ `pillow` + `fastapi/uvicorn`；
  - 仅挂载 `backend_assets:/app/data/assets:ro` 只读卷，**无数据库访问权限、无对象存储写权限、无平台密钥**；
  - 内存限制 `2g`（有 GPU 时可加 `deploy.resources.reservations.devices` 启用 CUDA），单实例一次只驻留 1 个热模型缓存（LRU 淘汰），避免多权重同时常驻导致 OOM；
  - 若运维配置了 `MODEL_INFERENCE_EXTERNAL_URL`，`backend` 也可无缝路由至外部 Triton / GPU 推理集群而无需启动本地 `infer-runner`。

---

## 7. 前端交互与页面集成

### 7.1 对话 & 工单确认卡（`packages/views/chat/components/chat-proposals.tsx` & `issue-detail.tsx`）
- 扩展现有提案区，新增 **`DataProcessingJobProposalCard`**：
  - 展示任务类型标签（`数据集合并` / `数据增强` / `视频抽帧` / `数据清洗去重` / `模型推理预标注`）、源数据集/视频/候选模型摘要、关键参数（如：`扩充 3 倍 · 预计 105 → 315 张 · 含已审核标注同步`、`预计抽帧 480 张`、`预计剔除 12 张重复/模糊图`、`自动选定最优模型：pcb-defect-v3 (mAP50=0.924 · 标签 100% 匹配 · 待推理 35 张)`）；
  - `proposed` 状态显示 **「确认执行」** 与 **「忽略」** 按钮；
  - `queued` / `running` 状态实时展示进度条（`已完成 140 / 315 · 正在生成增强图像与同步标注…` 或 `已推理 18 / 35 张 · 共生成 46 个预标注框…`）与 **「取消」** 按钮；
  - `succeeded` 状态展示产物摘要与一键跳转 **「查看新数据集版本」** 或 **「进入标注工作台核验预标注」** 链接。

### 7.2 标注工作台：模型自动预标注入口（`packages/views/annotations/annotation-workbench.tsx`）
- 顶部工具栏（标注员可见）新增 **「模型预标注」** 按钮，打开配置弹窗：
  - **模式切换**：
    - **自动加载平台最优匹配模型（默认）**：实时调用 `GET .../matching-models`，展示命中的最优模型名称、版本号、评估指标（如 `mAP50_95: 0.812 / mAP50: 0.935`）、标签映射对照表；若无标签一致模型则明确提示原因并允许切换为手动指定；
    - **指定平台模型**：从工作空间已发布模型下拉框选择模型资产与版本，自动校验标签一致性与支持显式标签映射；
  - **推理参数**：置信度阈值滑块（默认 `0.25`）、NMS IoU 阈值（默认 `0.45`）、推理范围（仅未标注图片 / 覆盖旧 AI 草稿，始终保护人工标注）；
  - 提交后工作台顶部展示实时进度条（`模型推理中 15/35`），完成后自动刷新当前图与任务列表中的 `ai_draft` 虚线预标注框，标注员可直接在画布上拖拽/缩放/改类精修。

### 7.3 资产中心人工操作台（`packages/views/assets/`）
1. **资产列表页顶部**：新增 **「从视频抽帧新建数据集」** 入口弹窗，支持 3 个来源 Tab：
   - **本地上传（≤1GB 直接上传 / 大文件自动走分片断点续传并展示进度与重试）**；
   - **资产库已有视频**；
   - **服务器本地目录**（当服务端开启白名单根目录时可见，支持目录树浏览与勾选单个/多个视频）；
   - 选择后自动调用 `probe-video` 展示时长/FPS/分辨率与实时预估抽帧数，确认即启动抽帧任务。
2. **数据集资产详情页（`asset-detail.tsx`）**：
   - 版本工具栏新增 **「数据增强」**、**「清洗去重」**、**「合并数据集」** 3 个弹窗向导：
     - **数据增强弹窗**：提供快捷倍率选择（`2×`、`3×`、`5×` 或自定义 `1.1× ~ 10×`）、算子复选框（翻转 / 正交旋转 / 亮度 / 对比度 / 伽马）与实时预估输出图数；当当前版本为已审核标注数据集时，清晰提示「将同步无损变换全部 bbox / polygon / mask 标注并保留可训练状态」。
     - **清洗去重弹窗**：支持先点击「立即体检」预览损坏/模糊/精确重复/相似重复统计与样本列表，再勾选规则提交清洗。
     - **合并弹窗**：选择当前版本 + 其它数据集版本，预览冲突与标签合并映射表后提交。
   - **任务进度与处理报告**：版本详情页新增「处理任务历史」抽屉/卡片，展示 `PROCESSING_REPORT.json` / `AUGMENTATION_MANIFEST.json` / `CLEANING_REPORT.json` 摘要与血缘链路。

---

## 8. 分阶段实施与验证计划

| 阶段 | 交付内容 | 核心验收标准 |
| --- | --- | --- |
| **Phase 1：基础设施 + 合并 + 清洗去重** | 迁移 `695`–`699` + `sqlc`；`server/pkg/dataprocess`（dHash / Laplacian 模糊 / 亮度 / 损坏检测 / COCO 合并）；`DataProcessingWorker`；REST API + Layer-4 路由守卫；`/mcp/data-processing` 首批 6 个工具；确认卡与进度推送 | 1. 体检接口准确识别测试集中的损坏图、模糊图、完全重复图与相似图；<br>2. 清洗/合并任务经确认卡执行后产出新版本 + 血缘，原版本零改动，COCO 标注与图片 ID 100% 对齐；<br>3. `strict_allowlist` 智能体调用 `confirm` 返回 `403`。 |
| **Phase 2：数据增强（含已审核标注无损同步）** | 纯 Go 正交旋转（90/180/270°）/ 翻转 / 亮度 / 对比度 / 伽马引擎；`bbox / polygon / coco_rle / png_ref` 精确变换；倍率采样器与硬上限护栏；`data_propose_augment` 工具与前端增强弹窗 | 1. 对已审核发布数据集执行 `3×` 扩充，产物图数为精确 `3N`，在内置标注工作台抽检每张增强图，框/多边形/掩码与像素 100% 严丝合缝；<br>2. 请求 `20×` 或超 20,000 张时服务端明确拦截拒绝；<br>3. 产物版本为 `published + verified + review=approved`，可直接导出 COCO/VOC/YOLO。 |
| **Phase 3：视频抽帧 + 1GB / 分片上传 / 本地目录** | Backend 镜像集成 `ffmpeg/ffprobe`；Nginx & 附件上传提至 `1G`；复接 `AssetTransferService` 分片上传视频 UI；`DATA_IMPORT_LOCAL_ROOTS` + `os.OpenRoot` 受控本地目录浏览；`data_probe_video` & `data_propose_extract_frames` | 1. 支持直接上传 ≤1GB 视频、分片断点续传大视频、以及读取白名单服务器目录视频；<br>2. 路径穿越（`../etc/passwd`、逃逸符号链接）单测 100% 拦截；<br>3. 5 种抽帧模式均按预期产出带时间戳命名的图像数据集，可直接发起标注任务。 |
| **Phase 4：模型推理预标注（标签一致择优 / 指定模型）** | `ModelSelector`（标签对齐 + `asset_evaluation` / `metadata.metrics` 指标择优）+ `InferenceExecutor` 抽象 + `infer-runner` 侧车（ONNX / YOLO `.pt`）+ `annotation_find_matching_models` / `annotation_propose_model_preannotate` + 工作台「模型预标注」弹窗 | 1. 存在多个模型时自动选中标签精确一致且评估主指标最高的模型版本；<br>2. 支持指定模型与显式标签映射，超集模型自动过滤无关类别；<br>3. 批量推理仅写 `ai_draft` 绝不覆盖人工 `marks`，工作台可直接编辑生成的虚线框。 |
| **Phase 5：资产页可视化向导 + 全量联调部署** | 资产页完整向导 UI、默认共享 MCP 注册、前后端全量单测（Go `make test` + Core/Views Vitest + `pnpm typecheck`）、`23000` 端口重新构建部署与实测 | 人工通道与智能体通道双闭环实测通过，完成旧镜像与构建缓存清理核验。 |

---

## 9. 风险与防护清单

| 风险 | 缓解措施 |
| --- | --- |
| 超大视频或高倍率增强打满容器内存/磁盘 | 流式 IO 不整包读内存；Worker 并发上限 2；`max_multiplier <= 10`、`max_output_images <= 20000`、`max_frames <= 10000`；执行前校检工作空间剩余配额；失败/取消自动清理临时目录 |
| `ffmpeg` 命令注入或恶意畸形视频挂死进程 | 严格参数切片调用 `exec.CommandContext`（无 shell），加 `-nostdin`、`-threads 2` 与单任务超时（如 30 分钟）；错误输出截断防日志撑爆 |
| 服务器本地目录导入引发目录遍历泄露 | 默认关闭（未配 `DATA_IMPORT_LOCAL_ROOTS` 则返回未启用）；启用后以只读卷挂载 + `os.OpenRoot` + 符号链接解析校验 + 常规文件白名单后缀校验 |
| 智能体绕过人工确认或反复提交相同任务 | Layer-4 `TaskPolicyGuard` 禁止 `task_token` 访问 `/confirm`；`operation_id` 唯一索引防重试建重单；单任务 `max_calls` 配额限制 |
| 选错模型或不同评估指标混比导致劣质预标注 | 仅比较已发布且已校验模型；`exact` 标签匹配优先于 `superset`；仅同指标键直接比大小并在 `ModelSelectionReport` 中完整披露指标键、评估记录 ID 与候选对比；且推理结果仅写入可撤销的 `ai_draft` 草稿层，绝不污染人工标注 |
| 模型权重加载 OOM 或恶意权重代码执行风险 | `infer-runner` 独立受限容器（2G 内存、只读资产卷、无 DB/凭据、单热模型 LRU）；优先推荐安全无代码执行的 `.onnx` 权重；若启用 PyTorch/YOLO `.pt` 加载，仅限加载经平台校验登记的托管模型资产并在隔离容器内执行 |
