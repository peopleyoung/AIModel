# 内置标注工作台：AI 预标注框与 2D 矩形框完整编辑修复方案规划

- **文档状态**：已确认并落地（Approved & Implemented — D1=A, D2=A, D3=A, D4=A）
- **日期**：2026-12-17
- **关联模块**：`packages/core/annotations/`、`packages/views/annotations/annotation-workbench.tsx`
- **关联文档**：`docs/engineering/builtin-annotation-and-capability-policy-plan.zh.md`

---

## 1. 背景与问题根因

在内置标注工作台（`AnnotationWorkbench`）中使用「数据与标注工程师」生成的 AI 预标注结果时，标注员反馈：**预标注的框无法编辑，看起来只能接受预标注结果**。

结合源码排查，该问题由 **4 个叠加的前端交互缺陷** 引起（后端数据结构与 API 已原生支持 `ai_draft` / `ai_accepted` / `ai_modified`，无需数据库变更）：

### 根因 1：`ai_draft` 预标注层是纯只读渲染，画布交互完全跳过该层
- `packages/views/annotations/annotation-workbench.tsx:581, 648-651`：渲染时先画虚线 `[AI]` 图层（`drawMark(m, true)`），再画人工层 `marks`；且 `isSelected = !isAI && m.id === selectedMarkId`，禁止选中 AI 草稿。
- `packages/views/annotations/annotation-workbench.tsx:704-731`：`select`（选择/编辑）工具的 `handlePointerDown` 只遍历 `marks` 做命中测试，完全忽略 `currentItem.ai_draft`。
- `packages/views/annotations/annotation-workbench.tsx:951-959, 1237-1257`：右侧「AI 预标注建议」面板只有显隐切换和「一键采纳全部 AI 草稿」，没有单条采纳/单条忽略；且全量采纳时随机生成新 `id`（`m_${uuid}`）而不是关联原草稿，导致：
  1. 采纳后原虚线 `[AI]` 框仍叠在下方造成双框重影；
  2. 再次点击「一键采纳全部 AI 草稿」会重复追加一份相同标注。

### 根因 2（最核心）：`bbox` 矩形框本身未实现任何移动或缩放交互
- `packages/views/annotations/annotation-workbench.tsx:132-142`：`dragStateRef.kind` 只有 `"none" | "pan" | "bbox" | "brush" | "move_vertex"`，**缺少 `move_bbox`（平移）和 `resize_bbox`（调大小）**。
- `packages/views/annotations/annotation-workbench.tsx:605-618`：选中 `bbox` 时仅将线宽从 `2` 变为 `3`，未绘制四角/四边缩放控制手柄（仅 `polygon` 绘制了顶点圆点）。
- `packages/views/annotations/annotation-workbench.tsx:720-730, 819-841`：在 `select` 模式下点击矩形框，仅调用 `setSelectedMarkId(hit?.id ?? null)` 后直接 `return`；`handlePointerMove` 仅处理了 `move_vertex`。因此无论 AI 采纳的框还是人工手画的框，都只能删除重画，无法拖移或微调边框。

### 根因 3：已有框无法直接修改标签类别（重分类）
- `packages/views/annotations/annotation-workbench.tsx:1207`：右侧标签列表点击仅切换后续新画框用的 `activeLabelId`。
- `packages/views/annotations/annotation-workbench.tsx:1275-1304`：右侧「当前图标注实例」列表仅提供选中与删除按钮，无法对已选中或已有框切换分类。AI 预标注类别误判时无法一键改类。

### 根因 4：附带编辑体验缺陷
- **初始工具硬编码为画框**：`annotation-workbench.tsx:100` 默认 `tool = "bbox"`，进入带有 AI 预标注的图片后直接点击/拖动预标注框会误画出新框。
- **拖拽中途触发自动保存与缺少 Undo 快照**：现有 `move_vertex`（第 822-840 行）在 `pointermove` 中直接 `setMarks` + `setDirty(true)`（且重复执行了两次 `editVersionRef.current += 1`），既没有在拖拽开始前压入 `undoStack`，又可能在拖住鼠标停顿超过 500ms 时提前触发自动保存。
- **掩码编辑丢失 AI 来源**：`handlePointerUp`（第 895 行）在画笔修改已采纳掩码时将 `origin` 写死为 `"human"`，而非 `"ai_modified"`。

---

## 2. 设计目标与约束

### 2.1 目标
1. **所有 2D 矩形框（人工手画 & AI 预标注采纳）均可完整编辑**：支持选中高亮、整体拖动平移、8 向控制手柄（4 角 + 4 边中点）缩放、动态鼠标光标、删除、修改标签类别、完整 Undo/Redo 与自动保存。
2. **AI 预标注“所见即可改”**：
   - 在选择工具下直接点击或拖动任意虚线 `[AI]` 预标注框，即可**自动将其转为正式标注并立即开始微调**（无需先点全量采纳再寻找目标框）；
   - 右侧「AI 预标注建议」面板支持**单条采纳、单条聚焦编辑、单条忽略**以及**一键采纳剩余草稿**；
   - 已被采纳的 AI 草稿自动去重并隐藏对应的原始虚线重影，刷新页面后仍保持一致。
3. **准确记录标注来源（`origin`）**：
   - 采纳后未改动：`ai_accepted`；
   - 采纳后发生位移、缩放、顶点拖拽、掩码涂改或标签变更：`ai_modified`；
   - 人工新建：`human`。
4. **零后端/数据库迁移成本**：严格复用现有 `server/pkg/annotation/annotation.go` 中的 `Mark` 字段与 `ValidateMarks` 校验规则，不新增表字段或接口。

### 2.2 与后端校验契约的对齐（`server/pkg/annotation/annotation.go`）
- `Mark.ID`：非空、≤ 100 字符、单图内唯一。采纳 AI 草稿时**优先复用原 `draft.id`**（若因极端情况与现有 `marks` 冲突则回退为新 ID），使 `marks` 与 `ai_draft` 无需新字段即可天然建立 1:1 对应关系（跨页面刷新持久有效）。
- `normalizeBBox`：要求 `w > 0 && h > 0`、`0 <= x < x+w <= width`、`0 <= y < y+h <= height`（后端会 `round2` 到 2 位小数）。前端平移/缩放过程强制约束最小尺寸 `MIN_BBOX_SIZE = 2`（像素）并严格钳制在 `[0, imageWidth] × [0, imageHeight]` 内。
- `Origin`：后端 `ValidateMarks` 在人工保存时允许 `human | ai_accepted | ai_modified`。

---

## 3. 详细交互与技术设计

### 3.1 2D 矩形框（`bbox`）画布交互设计

#### A. 选中态与 8 个控制手柄渲染
当 `isAnnotator && tool === "select"` 且当前选中的是 `bbox` 类型的正式标注时：
- 框线宽度 `3 / zoom`，绘制 **8 个控制手柄**（`nw`, `n`, `ne`, `e`, `se`, `s`, `sw`, `w`）：
  - 手柄在屏幕像素空间保持恒定可视尺寸（半边长 `HANDLE_HALF_PX = 4.5 / zoom`，命中容差 `HANDLE_HIT_PX = 8 / zoom`）；
  - 白底 + 标签色描边，视觉清晰，无论放大/缩小画面都不会变得过小或过大。
- 同时在框顶部标签文字旁显示来源/置信度微标（如 AI 采纳/微调状态，不遮挡框内目标）。

#### B. 命中检测优先级（`handlePointerDown` in `select` 模式）
按操作意图由精细到粗略依次命中，保证小框和重叠框都能准确点到：
1. **当前已选中 `bbox` 的 8 个缩放手柄** → 进入 `kind: "resize_bbox"`；
2. **当前已选中 `polygon` 的顶点** → 进入 `kind: "move_vertex"`；
3. **所有正式 `marks` 的框体/边界**（优先检测已选中框，其次按渲染倒序检测最上层，重叠时优先选面积较小者，避免大框完全吞掉内部小框）：
   - 命中 `bbox` → 选中并进入 `kind: "move_bbox"`（记录 `origBBox` 与起始偏移）；
   - 命中 `polygon` / `mask` → 选中该标注；
4. **可见且尚未采纳/忽略的 `ai_draft`（若 `showAIDraft === true`）**：
   - 命中 AI 预标注框 → **即时提升为正式标注（`origin: "ai_accepted"`）并选中**；若类型为 `bbox`，同时进入 `kind: "move_bbox"`，允许用户单次按下直接拖走微调；
5. **未命中任何目标** → 取消选中，进入画布平移 `kind: "pan"`。

#### C. 平移与缩放数学约束（纯函数）
- **平移（`move_bbox`）**：
  - `dx = ix - startX`，`dy = iy - startY`；
  - `nx = clamp(origX + dx, 0, imgWidth - origW)`，`ny = clamp(origY + dy, 0, imgHeight - origH)`；
  - 保持宽高 `origW, origH` 绝对不变，避免拖到画布边缘时把框挤扁。
- **缩放（`resize_bbox`）**：
  - 按 `handle`（`nw/n/ne/e/se/s/sw/w`）独立调整对应的 `x1 / y1 / x2 / y2`；
  - 坐标先 clamp 到 `[0, imgWidth]` / `[0, imgHeight]`；
  - 防止反向翻转与过小框：拖左边不超过 `x2 - MIN_BBOX_SIZE`，拖右边不小于 `x1 + MIN_BBOX_SIZE`（上下同理），最小尺寸 `MIN_BBOX_SIZE = 2` px；
  - 输出统一四舍五入到 `0.1px`（`Math.round(v * 10) / 10`），同步重算 `area = round1(w * h)`。

#### D. 动态鼠标光标反馈
在 `select` 模式下监听 `pointermove`（非拖拽态），实时计算悬停目标并更新 Canvas 光标样式（避免每次 React 重渲染整棵树，可直接更新 `canvasRef.current.style.cursor`）：
- 悬停 `nw` / `se`：`nwse-resize`；`ne` / `sw`：`nesw-resize`；`n` / `s`：`ns-resize`；`e` / `w`：`ew-resize`；
- 悬停 `polygon` 顶点：`grab`；
- 悬停 `bbox` 内部或可点选 AI 草稿框：`move`（拖拽中为 `grabbing`）；
- 悬停空白处：`grab`；
- 其他绘制工具（`bbox` / `polygon` / `brush` / `eraser`）：`crosshair`。

#### E. 拖拽事务化与 Undo/Auto-Save 修复
- 拖拽开始（`move_bbox` / `resize_bbox` / `move_vertex`）时：
  - 使用 `e.currentTarget.setPointerCapture(e.pointerId)` 防止鼠标拖出画布丢事件；
  - 记录 `beforeMarks = marks` 快照与 `hasMoved = false`；
  - 拖拽过程中只更新本地 `marks`（用于流畅 60fps Canvas 重绘），**不压 Undo 栈、不递增 `editVersionRef`、不触发 `setDirty(true)`**；
- 拖拽结束（`pointerup` / `pointercancel`）时：
  - 若 `hasMoved === true`（坐标确实发生变化）：
    - 一次性将 `beforeMarks` 压入 `undoStack`（清空 `redoStack`）；
    - 将被编辑条目的 `origin` 从 `"ai_accepted"` 升级为 `"ai_modified"`；
    - `editVersionRef.current += 1` 且 `setDirty(true)`，触发 500ms 防抖自动保存。
  - 若只是单纯点击未移动（例如只为了选中一个已采纳的框），则不产生多余 Undo 记录和无效保存请求。
  - 若点击的是原本未采纳的 `ai_draft` 且未拖动：保留本次单条采纳为 `ai_accepted` 并记录 Undo 与自动保存。

---

### 3.2 AI 预标注建议（`ai_draft`）交互闭环

#### A. 草稿状态派生与去重（零后端改动）
针对当前图片 `currentItem.ai_draft` 中的每条草稿 `d`：
- **已采纳（accepted）**：`marks.some((m) => m.id === d.id)`（通过采纳时保留 `d.id` 实现，刷新页面后依然准确识别）；
- **本次忽略（dismissed）**：保存在工作台前端状态 `dismissedDraftIdsByItem: Record<itemId, Set<string>>`（用户可针对单条明显误检的 AI 框点「忽略」，立即从画布虚线层隐藏，也支持「恢复已忽略」）；
- **待处理（pending）**：既未采纳也未忽略的草稿。

画布渲染 AI 虚线层时，**只渲染处于「待处理」状态的 `ai_draft`**，彻底消除「采纳后虚线与实线重叠」的视觉噪音。

#### B. 右侧「AI 预标注建议」面板升级
在 `currentItem.ai_draft.length > 0` 时展示：
- 顶部栏：`AI 预标注建议 (待处理数 / 总数)` + 显隐眼睛按钮；
- 逐条草稿列表（每一条展示颜色点 + 标签名 + 几何类型 + 置信度百分比（若有 `score`））：
  - **已采纳条目**：显示「已采纳」轻徽标，点击可定位选中 `marks` 中对应的正式框；
  - **待处理条目**：提供：
    1. 点击条目主体 / 「编辑」按钮 → 采纳该条为正式标注、自动切换为 `select` 工具并选中该框，立即可在画布拖移/缩放；
    2. 「采纳」✓ 按钮 → 单条采纳加入 `marks`；
    3. 「忽略」✕ 按钮 → 标记本次忽略，隐藏画布虚线框（不进入 `marks`）。
- 底部批量按钮：
  - **「采纳全部待处理 (N)」**（仅采纳 pending 条目，自动跳过已采纳与已忽略条目，绝不重复追加；N=0 时置灰显示「已全部处理」）；
  - 若有被忽略的草稿，提供小字按钮「恢复已忽略 (K)」。

---

### 3.3 已有框标签修改（重分类）与多边形/掩码一致性

1. **右侧「当前图标注实例」列表增强**：
   - 每条实例显示颜色点、标签选择下拉框（`isAnnotator` 时可直接切换为 `task.spec.labels` 中允许该几何形态的任意标签）、几何类型徽标、来源标记（如 `AI` / `AI已改`）与删除按钮。
   - 切换标签后：同步更新 `label_id`、将 `origin === "ai_accepted"` 升级为 `"ai_modified"`、记入 Undo 并触发自动保存。
2. **快捷键联动（可选，见待决策项 D2）**：
   - 在右侧「当前选中标注」或在 `select` 模式下选中某框时，支持按标签热键或点击标签列表快速修改当前选中框的类别（具体交互方式见下方 D2）。
3. **掩码编辑来源保留**：
   - `handlePointerUp` 中笔刷/橡皮擦修改已有掩码时，若原掩码 `origin` 为 `"ai_accepted"` 或 `"ai_modified"`，更新为 `"ai_modified"`，否则为 `"human"`。

---

### 3.4 切换图片时的工具模式适配

当标注员切换图片到一张**存在待处理 AI 预标注（`pendingDrafts.length > 0`）**的图片时：
- 若当前没有任何手绘中的草稿框/多边形，考虑是否自动切到 `select` 工具或保留当前工具（见下方待决策项 D1）。
- 顶部工具栏按钮文案补全：`选择/编辑 (V)`、`画框 (R)`，让用户一眼区分编辑模式和新建模式。

---

## 4. 模块划分与文件改动清单

严格遵守 `AGENTS.md` 分层与测试规范：

| 文件路径 | 变更类型 | 职责说明 |
| --- | --- | --- |
| `packages/core/annotations/geometry.ts` | 新增 | 纯函数模块（无 DOM/React 依赖）：`getBBoxHandles`、`hitTestBBoxHandle`、`hitTestBBox`、`moveBBox`、`resizeBBox`、`cursorForHandle`、`promoteAIDraftToMark`、`partitionAIDrafts`、`updateMarkLabel`、`markOriginAfterEdit` |
| `packages/core/annotations/geometry.test.ts` | 新增 | `// @vitest-environment node` 单元测试矩阵：8 向缩放、边界钳制、最小尺寸、防翻转、重叠框面积优先命中、AI 草稿去重与状态流转 |
| `packages/core/annotations/index.ts` | 修改 | 导出 `geometry.ts` 中的纯函数与类型 |
| `packages/views/annotations/annotation-workbench.tsx` | 修改 | 接入 8 手柄渲染、平移/缩放交互、直接点选 AI 草稿提升编辑、右侧逐条 AI 草稿面板、实例行标签切换、动态鼠标光标、拖拽事务化 Undo/Auto-Save 修复 |
| `packages/views/annotations/annotations.test.tsx` | 修改 | 补齐组件回归测试：直接点选/拖动 AI 预标注框进入 `ai_modified`、拖拽 `bbox` 平移与缩放手柄、单条采纳/忽略与防重复全量采纳、已有框重分类修改标签 |

> **零后端代码修改、零 SQL 迁移**。后端 `server/pkg/annotation/annotation.go` 的 `ValidateMarks` 已经完整校验 `ai_accepted` / `ai_modified` 和 `bbox` 边界。

---

## 5. 待审核决策项

开工前请确认以下 4 个交互细节（已标注推荐项）：

| 编号 | 决策点 | 选项 | 推荐方案 |
| --- | --- | --- | --- |
| **D1** | **进入包含 AI 预标注的图片时默认工具** | **A（推荐）**：当图片存在待处理 AI 预标注时自动切换为「选择/编辑 (`V`)」，没有 AI 预标注（空白图）时保持/切回「画框 (`R`)」<br>**B**：始终保持用户上一次手动选择的工具，不自动切换 | **选 A**（最符合「有预标注先改框，无预标注直接画」直觉，同时保留快捷键 `V`/`R` 一键切换） |
| **D2** | **在画布已选中某个框时，点击右侧「标签列表」或按标签快捷键的行为** | **A（推荐）**：在「选择/编辑 (`V`)」模式下且已选中框时，点击右侧标签或按标签热键**直接修改当前选中框的类别**（并同步设 `activeLabelId`）；未选中框或在画框模式下仅切换下次新建框的默认标签<br>**B**：右侧标签列表永远只改新建框默认标签，仅在「当前图标注实例」列表的下拉框里修改已有框类别 | **选 A**（高频场景下点框 → 按 `1`/`2` 或点标签即可毫秒改类，同时实例列表也保留下拉框） |
| **D3** | **删除一条由 AI 采纳而来的框后，原虚线 AI 草稿是否重新出现** | **A（推荐）**：删除已采纳的 AI 框时，顺便把该 `draft.id` 加入本次会话的「已忽略」集合，画布上**不会**立刻又冒出虚线框（可在 AI 面板点「恢复已忽略」找回）<br>**B**：删除后立刻重新显示为待处理的虚线 AI 框 | **选 A**（标注员删掉误检框时预期是“框消失”，不会困惑“为什么删不掉又变成虚线了”） |
| **D4** | **在画框模式 (`R`) 下，是否也允许直接点选/调整已有框？** | **A（推荐）**：仅在「选择/编辑 (`V`)」模式下移动/缩放已有框，画框模式 (`R`) 专注连续拉新框（避免在密集目标/重叠区域画新框时误拖旧框）；同时支持按住 `Space` 拖动画布<br>**B**：画框模式下点击已有框边缘手柄也能直接缩放 | **选 A**（工业缺陷密集标注中框经常重叠，画框模式若混入旧框拖拽极易误操作） |

---

## 6. 测试与交付验收清单

1. **核心单测**：`pnpm --filter @multica/core exec vitest run annotations/geometry.test.ts annotations/schemas.test.ts` 全部通过。
2. **工作台组件回归测试**：`pnpm --filter @multica/views exec vitest run annotations/annotations.test.tsx` 全部通过。
3. **静态检查**：`pnpm typecheck` 与修改文件的 `eslint` 0 error。
4. **23000 端口部署与手工验收**：
   - 打开已有 AI 预标注的任务，确认无需先点「一键采纳」即可直接点击/拖动虚线 `[AI]` 框调整位置和 8 方向大小；
   - 确认调整后框自动转为实线、原虚线重影消失、来源标记为 `AI已改`、500ms 自动保存且切换上/下一张后改动持久化；
   - 确认单条采纳、单条忽略、一键采纳剩余（不重复）、修改框标签、删除已采纳框（不回弹虚线）、Ctrl+Z 撤销 / Ctrl+Shift+Z 重做全部正常。
