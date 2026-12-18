"""Lightweight local model inference sidecar (infer-runner) for AIModel.

Mounts managed asset storage read-only (ASSET_ROOT, default /app/data/assets)
with zero database or workspace secret access. Supports ONNX Runtime (YOLOv8 /
YOLOv11 / standard detection & segmentation ONNX models) out-of-the-box on CPU
(and CUDAExecutionProvider when GPU drivers are present), plus optional
Ultralytics .pt fallback when installed.
"""

from __future__ import annotations

import os
import time
from pathlib import Path
from typing import Any

import numpy as np
from fastapi import FastAPI, HTTPException
from PIL import Image
from pydantic import BaseModel, Field

ASSET_ROOT = Path(os.environ.get("ASSET_STORAGE_LOCAL_DIR", "/app/data/assets")).resolve()
MAX_BATCH_IMAGES = 64

app = FastAPI(title="AIModel Inference Runner", version="1.0.0")


class ModelRef(BaseModel):
    asset_id: str = ""
    version_id: str = ""
    framework: str = ""
    format: str = ""
    task_type: str = ""
    weights_object_key: str
    classes: list[str] = Field(default_factory=list)
    input_size: int = 640


class ImageRef(BaseModel):
    item_id: str
    object_key: str
    width: int = 0
    height: int = 0


class InferOptions(BaseModel):
    confidence_threshold: float = 0.25
    iou_threshold: float = 0.45
    max_detections: int = 100
    device: str = "auto"


class InferBatchRequest(BaseModel):
    model: ModelRef
    images: list[ImageRef]
    options: InferOptions = Field(default_factory=InferOptions)


class _ModelCache:
    """Single-slot LRU model cache keeping memory usage bounded."""

    def __init__(self) -> None:
        self.key: str | None = None
        self.backend: str = ""
        self.device: str = "cpu"
        self.session: Any = None

    def get_or_load(self, weights_path: Path, device_pref: str) -> tuple[str, str, Any]:
        cache_key = f"{weights_path}:{weights_path.stat().st_mtime_ns}:{device_pref}"
        if self.key == cache_key and self.session is not None:
            return self.backend, self.device, self.session

        ext = weights_path.suffix.lower()
        if ext == ".onnx":
            import onnxruntime as ort

            avail = ort.get_available_providers()
            if device_pref != "cpu" and "CUDAExecutionProvider" in avail:
                providers = ["CUDAExecutionProvider", "CPUExecutionProvider"]
                dev = "cuda"
            else:
                providers = ["CPUExecutionProvider"]
                dev = "cpu"
            sess_opts = ort.SessionOptions()
            sess_opts.intra_op_num_threads = max(1, min(4, os.cpu_count() or 2))
            sess = ort.InferenceSession(str(weights_path), sess_options=sess_opts, providers=providers)
            self.key = cache_key
            self.backend = "onnxruntime"
            self.device = dev
            self.session = sess
            return self.backend, self.device, self.session

        if ext in {".pt", ".pth"}:
            try:
                from ultralytics import YOLO  # type: ignore
            except ImportError as exc:
                raise HTTPException(
                    status_code=422,
                    detail="当前推理侧车默认内置 ONNXRuntime，暂未安装 PyTorch/Ultralytics；请导出 ONNX 权重或配置外部推理服务 MODEL_INFERENCE_EXTERNAL_URL",
                ) from exc
            model = YOLO(str(weights_path))
            self.key = cache_key
            self.backend = "ultralytics"
            self.device = "cpu" if device_pref == "cpu" else "auto"
            self.session = model
            return self.backend, self.device, self.session

        raise HTTPException(status_code=422, detail=f"不支持的权重格式: {ext}")


_cache = _ModelCache()


def _resolve_asset_path(object_key: str) -> Path:
    clean = object_key.strip().lstrip("/")
    if not clean or ".." in Path(clean).parts:
        raise HTTPException(status_code=400, detail="invalid object_key")
    # Managed local assetstore places sealed objects under <root>/objects/<key>
    # or directly under <root>/<key>. Check both safely inside ASSET_ROOT.
    for candidate_rel in (Path("objects") / clean, Path(clean)):
        full = (ASSET_ROOT / candidate_rel).resolve()
        try:
            full.relative_to(ASSET_ROOT)
        except ValueError as exc:
            raise HTTPException(status_code=400, detail="object_key escapes asset root") from exc
        if full.is_file():
            return full
    raise HTTPException(status_code=404, detail=f"asset object not found: {clean}")


def _letterbox(img: Image.Image, target_size: int) -> tuple[np.ndarray, float, float, float]:
    orig_w, orig_h = img.size
    scale = min(target_size / max(orig_w, 1), target_size / max(orig_h, 1))
    new_w = max(1, int(round(orig_w * scale)))
    new_h = max(1, int(round(orig_h * scale)))
    resized = img.resize((new_w, new_h), Image.Resampling.BILINEAR)
    canvas = Image.new("RGB", (target_size, target_size), (114, 114, 114))
    pad_x = (target_size - new_w) // 2
    pad_y = (target_size - new_h) // 2
    canvas.paste(resized, (pad_x, pad_y))
    arr = np.asarray(canvas, dtype=np.float32) / 255.0
    arr = np.transpose(arr, (2, 0, 1))[None, ...]  # NCHW
    return arr, scale, float(pad_x), float(pad_y)


def _nms_xyxy(boxes: np.ndarray, scores: np.ndarray, iou_thresh: float, max_det: int) -> list[int]:
    if len(boxes) == 0:
        return []
    order = np.argsort(-scores)
    keep: list[int] = []
    x1, y1, x2, y2 = boxes[:, 0], boxes[:, 1], boxes[:, 2], boxes[:, 3]
    areas = np.maximum(0.0, x2 - x1) * np.maximum(0.0, y2 - y1)
    while order.size > 0 and len(keep) < max_det:
        i = int(order[0])
        keep.append(i)
        if order.size == 1:
            break
        rest = order[1:]
        xx1 = np.maximum(x1[i], x1[rest])
        yy1 = np.maximum(y1[i], y1[rest])
        xx2 = np.minimum(x2[i], x2[rest])
        yy2 = np.minimum(y2[i], y2[rest])
        inter = np.maximum(0.0, xx2 - xx1) * np.maximum(0.0, yy2 - yy1)
        union = areas[i] + areas[rest] - inter + 1e-6
        iou = inter / union
        order = rest[iou <= iou_thresh]
    return keep


def _decode_yolo_onnx(
    outputs: list[np.ndarray],
    orig_w: int,
    orig_h: int,
    scale: float,
    pad_x: float,
    pad_y: float,
    classes: list[str],
    opts: InferOptions,
) -> list[dict[str, Any]]:
    if not outputs:
        return []
    pred = np.asarray(outputs[0])
    if pred.ndim == 3:
        pred = pred[0]
    if pred.ndim != 2:
        return []

    # Case 1: End-to-end NMS-exported ONNX [N, 6] => [x1, y1, x2, y2, score, class_id]
    if pred.shape[1] == 6 and pred.shape[0] > 0:
        scores = pred[:, 4]
        mask = scores >= opts.confidence_threshold
        pred = pred[mask]
        results = []
        for row in pred[: opts.max_detections]:
            x1, y1, x2, y2, score, cls_f = row.tolist()
            x1 = max(0.0, min(float(orig_w), (x1 - pad_x) / scale))
            y1 = max(0.0, min(float(orig_h), (y1 - pad_y) / scale))
            x2 = max(0.0, min(float(orig_w), (x2 - pad_x) / scale))
            y2 = max(0.0, min(float(orig_h), (y2 - pad_y) / scale))
            if x2 <= x1 or y2 <= y1:
                continue
            cls_id = int(round(cls_f))
            cls_name = classes[cls_id] if 0 <= cls_id < len(classes) else str(cls_id)
            results.append(
                {
                    "class_id": cls_id,
                    "class_name": cls_name,
                    "score": round(float(score), 4),
                    "geometry": "bbox",
                    "bbox": [round(x1, 2), round(y1, 2), round(x2 - x1, 2), round(y2 - y1, 2)],
                }
            )
        return results

    # Case 2: Standard YOLOv8/v11 ONNX [4+C, N] -> transpose to [N, 4+C]
    if pred.shape[0] < pred.shape[1]:
        pred = pred.T
    if pred.shape[1] < 5:
        return []

    num_classes = len(classes) if classes else pred.shape[1] - 4
    if pred.shape[1] == 5 + num_classes:
        # YOLOv5 format: [cx, cy, w, h, obj, cls0..clsC-1]
        obj = pred[:, 4:5]
        cls_scores = pred[:, 5 : 5 + num_classes] * obj
    else:
        # YOLOv8/v11 format: [cx, cy, w, h, cls0..clsC-1, ...]
        cls_scores = pred[:, 4 : 4 + num_classes]

    class_ids = np.argmax(cls_scores, axis=1)
    scores = cls_scores[np.arange(len(pred)), class_ids]
    keep_mask = scores >= opts.confidence_threshold
    if not np.any(keep_mask):
        return []

    sel_boxes = pred[keep_mask, :4]
    sel_scores = scores[keep_mask]
    sel_classes = class_ids[keep_mask]

    cx, cy, bw, bh = sel_boxes[:, 0], sel_boxes[:, 1], sel_boxes[:, 2], sel_boxes[:, 3]
    xyxy = np.stack([cx - bw / 2, cy - bh / 2, cx + bw / 2, cy + bh / 2], axis=1)

    # Class-aware NMS
    final_preds: list[dict[str, Any]] = []
    for cid in np.unique(sel_classes):
        idx = np.where(sel_classes == cid)[0]
        kept_local = _nms_xyxy(xyxy[idx], sel_scores[idx], opts.iou_threshold, opts.max_detections)
        for li in kept_local:
            gi = idx[li]
            x1 = max(0.0, min(float(orig_w), (float(xyxy[gi, 0]) - pad_x) / scale))
            y1 = max(0.0, min(float(orig_h), (float(xyxy[gi, 1]) - pad_y) / scale))
            x2 = max(0.0, min(float(orig_w), (float(xyxy[gi, 2]) - pad_x) / scale))
            y2 = max(0.0, min(float(orig_h), (float(xyxy[gi, 3]) - pad_y) / scale))
            if x2 <= x1 or y2 <= y1:
                continue
            cls_id = int(cid)
            cls_name = classes[cls_id] if 0 <= cls_id < len(classes) else str(cls_id)
            final_preds.append(
                {
                    "class_id": cls_id,
                    "class_name": cls_name,
                    "score": round(float(sel_scores[gi]), 4),
                    "geometry": "bbox",
                    "bbox": [round(x1, 2), round(y1, 2), round(x2 - x1, 2), round(y2 - y1, 2)],
                }
            )
    final_preds.sort(key=lambda item: item["score"], reverse=True)
    return final_preds[: opts.max_detections]


@app.get("/healthz")
def healthz() -> dict[str, Any]:
    providers: list[str] = []
    try:
        import onnxruntime as ort

        providers = ort.get_available_providers()
    except Exception:
        pass
    return {
        "status": "ok",
        "asset_root_exists": ASSET_ROOT.exists(),
        "onnx_providers": providers,
    }


@app.post("/v1/infer-batch")
def infer_batch(req: InferBatchRequest) -> dict[str, Any]:
    if len(req.images) == 0:
        return {"backend": "none", "device": "cpu", "results": []}
    if len(req.images) > MAX_BATCH_IMAGES:
        raise HTTPException(status_code=400, detail=f"batch exceeds max {MAX_BATCH_IMAGES} images")

    weights_path = _resolve_asset_path(req.model.weights_object_key)
    backend, device, session = _cache.get_or_load(weights_path, req.options.device)

    results: list[dict[str, Any]] = []
    if backend == "onnxruntime":
        inp = session.get_inputs()[0]
        inp_name = inp.name
        target_size = req.model.input_size or 640
        if len(inp.shape) == 4 and isinstance(inp.shape[2], int) and inp.shape[2] > 0:
            target_size = int(inp.shape[2])

        for img_ref in req.images:
            t0 = time.perf_counter()
            try:
                img_path = _resolve_asset_path(img_ref.object_key)
                with Image.open(img_path) as im:
                    rgb = im.convert("RGB")
                    orig_w, orig_h = rgb.size
                    tensor, scale, pad_x, pad_y = _letterbox(rgb, target_size)
                outputs = session.run(None, {inp_name: tensor})
                preds = _decode_yolo_onnx(
                    outputs, orig_w, orig_h, scale, pad_x, pad_y, req.model.classes, req.options
                )
                results.append(
                    {
                        "item_id": img_ref.item_id,
                        "predictions": preds,
                        "latency_ms": round((time.perf_counter() - t0) * 1000, 2),
                    }
                )
            except Exception as exc:
                results.append({"item_id": img_ref.item_id, "predictions": [], "error": str(exc)})
    else:
        # Ultralytics backend
        for img_ref in req.images:
            t0 = time.perf_counter()
            try:
                img_path = _resolve_asset_path(img_ref.object_key)
                preds_out = session.predict(
                    source=str(img_path),
                    conf=req.options.confidence_threshold,
                    iou=req.options.iou_threshold,
                    max_det=req.options.max_detections,
                    verbose=False,
                )
                preds: list[dict[str, Any]] = []
                if preds_out:
                    r0 = preds_out[0]
                    names = getattr(r0, "names", {}) or {}
                    if r0.boxes is not None:
                        for box in r0.boxes:
                            x1, y1, x2, y2 = box.xyxy[0].tolist()
                            cid = int(box.cls[0].item())
                            score = float(box.conf[0].item())
                            cls_name = (
                                req.model.classes[cid]
                                if 0 <= cid < len(req.model.classes)
                                else str(names.get(cid, cid))
                            )
                            preds.append(
                                {
                                    "class_id": cid,
                                    "class_name": cls_name,
                                    "score": round(score, 4),
                                    "geometry": "bbox",
                                    "bbox": [round(x1, 2), round(y1, 2), round(x2 - x1, 2), round(y2 - y1, 2)],
                                }
                            )
                results.append(
                    {
                        "item_id": img_ref.item_id,
                        "predictions": preds,
                        "latency_ms": round((time.perf_counter() - t0) * 1000, 2),
                    }
                )
            except Exception as exc:
                results.append({"item_id": img_ref.item_id, "predictions": [], "error": str(exc)})

    return {"backend": backend, "device": device, "results": results}
