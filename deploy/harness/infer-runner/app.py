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
    input_size: int = 0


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
                    detail="ultralytics_backend_unavailable",
                ) from exc
            model = YOLO(str(weights_path))
            self.key = cache_key
            self.backend = "ultralytics"
            self.device = "cpu" if device_pref == "cpu" else "auto"
            self.session = model
            return self.backend, self.device, self.session

        raise HTTPException(status_code=422, detail="unsupported_weights_format")


_cache = _ModelCache()


def _resolve_asset_path(object_key: str) -> Path:
    clean = object_key.strip().lstrip("/")
    if not clean or ".." in Path(clean).parts:
        raise HTTPException(status_code=400, detail="invalid_asset_reference")
    # Managed local assetstore places sealed objects under <root>/objects/<key>
    # or directly under <root>/<key>. Check both safely inside ASSET_ROOT.
    for candidate_rel in (Path("objects") / clean, Path(clean)):
        full = (ASSET_ROOT / candidate_rel).resolve()
        try:
            full.relative_to(ASSET_ROOT)
        except ValueError as exc:
            raise HTTPException(status_code=400, detail="invalid_asset_reference") from exc
        if full.is_file():
            return full
    raise HTTPException(status_code=404, detail="asset_not_found")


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


def _prediction_matrix(raw: np.ndarray) -> np.ndarray:
    matrix = np.asarray(raw)
    if matrix.ndim == 3:
        if matrix.shape[0] != 1:
            raise ValueError("invalid_prediction_batch")
        matrix = matrix[0]
    if matrix.ndim != 2:
        raise ValueError("invalid_prediction_rank")
    return matrix


def _orient_prediction_matrix(matrix: np.ndarray, widths: set[int]) -> np.ndarray:
    if matrix.shape[1] in widths:
        return matrix
    if matrix.shape[0] in widths:
        return matrix.T
    raise ValueError("invalid_prediction_shape")


def _unletterbox_point(x: float, y: float, orig_w: int, orig_h: int, scale: float, pad_x: float, pad_y: float) -> list[float]:
    return [
        round(max(0.0, min(float(orig_w), (x - pad_x) / scale)), 2),
        round(max(0.0, min(float(orig_h), (y - pad_y) / scale)), 2),
    ]


def _ordered_contour(mask: np.ndarray) -> list[tuple[float, float]]:
    """Return an ordered pixel contour while preserving concave boundaries."""
    ys, xs = np.where(mask)
    if len(xs) == 0:
        return []
    padded = np.pad(mask, 1, constant_values=False)
    x, y = xs + 1, ys + 1
    top = ~padded[y - 1, x]
    right = ~padded[y, x + 1]
    bottom = ~padded[y + 1, x]
    left = ~padded[y, x - 1]
    segments: list[tuple[tuple[float, float], tuple[float, float]]] = []
    for selector, start_offset, end_offset in ((top, (0, 0), (1, 0)), (right, (1, 0), (1, 1)), (bottom, (1, 1), (0, 1)), (left, (0, 1), (0, 0))):
        for px, py in zip(x[selector] - 1, y[selector] - 1):
            segments.append(((float(px + start_offset[0]), float(py + start_offset[1])), (float(px + end_offset[0]), float(py + end_offset[1]))))
    if not segments:
        return []
    next_points: dict[tuple[float, float], list[tuple[float, float]]] = {}
    for start, end in segments:
        next_points.setdefault(start, []).append(end)
    contours: list[list[tuple[float, float]]] = []
    for start, options in next_points.items():
        while options:
            current = start
            contour = [start]
            for _ in range(len(segments)):
                choices = next_points.get(current, [])
                if not choices:
                    break
                current = choices.pop()
                contour.append(current)
                if current == start:
                    break
            if len(contour) > 3 and contour[-1] == start:
                contours.append(contour[:-1])
    if not contours:
        return []
    def area(ring: list[tuple[float, float]]) -> float:
        return abs(sum(ring[index][0] * ring[(index + 1) % len(ring)][1] - ring[(index + 1) % len(ring)][0] * ring[index][1] for index in range(len(ring)))) / 2.0
    return max(contours, key=area)


def _mask_polygon(mask: np.ndarray, target_size: int, box: np.ndarray) -> list[tuple[float, float]]:
    if mask.ndim != 2 or target_size <= 0 or not np.any(mask):
        x0, y0, x1, y1 = box.tolist()
        return [(x0, y0), (x1, y0), (x1, y1), (x0, y1)]
    x0, y0, x1, y1 = np.clip(box, 0, target_size).tolist()
    if x1 <= x0 or y1 <= y0:
        return []
    mask_height, mask_width = mask.shape
    low_x0 = max(0, min(mask_width, int(np.floor(x0 * mask_width / target_size))))
    low_y0 = max(0, min(mask_height, int(np.floor(y0 * mask_height / target_size))))
    low_x1 = max(0, min(mask_width, int(np.ceil(x1 * mask_width / target_size))))
    low_y1 = max(0, min(mask_height, int(np.ceil(y1 * mask_height / target_size))))
    clipped_low = np.zeros_like(mask, dtype=bool)
    clipped_low[low_y0:low_y1, low_x0:low_x1] = mask[low_y0:low_y1, low_x0:low_x1]
    clipped = _resize_mask(clipped_low, target_size)
    contour = _ordered_contour(clipped)
    if len(contour) >= 3:
        return contour
    return [(float(x0), float(y0)), (float(x1), float(y0)), (float(x1), float(y1)), (float(x0), float(y1))]


def _resize_mask(mask: np.ndarray, target_size: int) -> np.ndarray:
    if mask.shape == (target_size, target_size):
        return mask
    ys = np.minimum((np.arange(target_size) * mask.shape[0] / target_size).astype(int), mask.shape[0] - 1)
    xs = np.minimum((np.arange(target_size) * mask.shape[1] / target_size).astype(int), mask.shape[1] - 1)
    return mask[np.ix_(ys, xs)]


def _decode_yolo_onnx(
    outputs: list[np.ndarray],
    orig_w: int,
    orig_h: int,
    scale: float,
    pad_x: float,
    pad_y: float,
    classes: list[str],
    opts: InferOptions,
    task_type: str = "",
    target_size: int = 0,
) -> list[dict[str, Any]]:
    if not outputs:
        return []
    if any(not np.all(np.isfinite(np.asarray(output))) for output in outputs):
        raise ValueError("invalid_prediction_values")
    is_segmentation = task_type.strip().lower() == "yolo_seg"
    if is_segmentation:
        if len(outputs) < 2:
            raise ValueError("segmentation_proto_missing")
        proto = np.asarray(outputs[1])
        if proto.ndim == 4:
            if proto.shape[0] != 1:
                raise ValueError("invalid_segmentation_proto")
            proto = proto[0]
        if proto.ndim != 3 or proto.shape[0] != 32 or proto.shape[1] <= 0 or proto.shape[2] <= 0:
            raise ValueError("invalid_segmentation_proto")
        count = len(classes)
        if count <= 0:
            raise ValueError("segmentation_classes_missing")
        widths = {4 + count + 32, 5 + count + 32}
        pred = _orient_prediction_matrix(_prediction_matrix(outputs[0]), widths)
        objectness = pred.shape[1] == 5 + count + 32
        cls_start = 5 if objectness else 4
        cls_scores = pred[:, cls_start : cls_start + count]
        if objectness:
            cls_scores = cls_scores * pred[:, 4:5]
        if len(pred) == 0:
            return []
        class_ids = np.argmax(cls_scores, axis=1)
        scores = cls_scores[np.arange(len(pred)), class_ids]
        keep = scores >= opts.confidence_threshold
        if not np.any(keep):
            return []
        boxes = pred[keep, :4]
        selected_scores = scores[keep]
        selected_classes = class_ids[keep]
        coefficients = pred[keep, cls_start + count : cls_start + count + 32]
        cx, cy, bw, bh = boxes[:, 0], boxes[:, 1], boxes[:, 2], boxes[:, 3]
        xyxy = np.stack([cx - bw / 2, cy - bh / 2, cx + bw / 2, cy + bh / 2], axis=1)
        proto_flat = proto.reshape(32, -1)
        final: list[dict[str, Any]] = []
        for cid in np.unique(selected_classes):
            indices = np.where(selected_classes == cid)[0]
            kept = _nms_xyxy(xyxy[indices], selected_scores[indices], opts.iou_threshold, opts.max_detections)
            for local in kept:
                index = indices[local]
                model_box = xyxy[index]
                x1 = max(0.0, min(float(orig_w), (float(model_box[0]) - pad_x) / scale))
                y1 = max(0.0, min(float(orig_h), (float(model_box[1]) - pad_y) / scale))
                x2 = max(0.0, min(float(orig_w), (float(model_box[2]) - pad_x) / scale))
                y2 = max(0.0, min(float(orig_h), (float(model_box[3]) - pad_y) / scale))
                if x2 <= x1 or y2 <= y1:
                    continue
                logits = coefficients[index] @ proto_flat
                mask = (1.0 / (1.0 + np.exp(-np.clip(logits, -60, 60)))).reshape(proto.shape[1:]) >= 0.5
                model_target_size = target_size or max(int(round((orig_w * scale) if orig_w >= orig_h else (orig_h * scale))), 1)
                model_box_for_mask = np.array([float(model_box[0]), float(model_box[1]), float(model_box[2]), float(model_box[3])])
                ring = _mask_polygon(mask, model_target_size, model_box_for_mask)
                polygons = [[coordinate for point in ring for coordinate in _unletterbox_point(point[0], point[1], orig_w, orig_h, scale, pad_x, pad_y)]]
                cls_id = int(cid)
                final.append({
                    "class_id": cls_id,
                    "class_name": classes[cls_id] if 0 <= cls_id < len(classes) else str(cls_id),
                    "score": round(float(selected_scores[index]), 4),
                    "geometry": "polygon",
                    "bbox": [round(x1, 2), round(y1, 2), round(x2 - x1, 2), round(y2 - y1, 2)],
                    "polygons": polygons,
                })
        final.sort(key=lambda item: item["score"], reverse=True)
        return final[: opts.max_detections]

    pred = _prediction_matrix(outputs[0])
    if pred.shape[1] == 6:
        rows = pred
        if rows.shape[0] == 0:
            return []
        if not np.all(np.isfinite(rows)):
            raise ValueError("invalid_prediction_values")
        rows = rows[rows[:, 4] >= opts.confidence_threshold]
        results: list[dict[str, Any]] = []
        for row in rows[: opts.max_detections]:
            x1, y1, x2, y2, score, cls_f = row.tolist()
            x1, y1 = max(0.0, min(float(orig_w), (x1 - pad_x) / scale)), max(0.0, min(float(orig_h), (y1 - pad_y) / scale))
            x2, y2 = max(0.0, min(float(orig_w), (x2 - pad_x) / scale)), max(0.0, min(float(orig_h), (y2 - pad_y) / scale))
            if x2 <= x1 or y2 <= y1:
                continue
            cls_id = int(round(cls_f))
            results.append({"class_id": cls_id, "class_name": classes[cls_id] if 0 <= cls_id < len(classes) else str(cls_id), "score": round(float(score), 4), "geometry": "bbox", "bbox": [round(x1, 2), round(y1, 2), round(x2 - x1, 2), round(y2 - y1, 2)]})
        return results
    count = len(classes)
    if count > 0:
        pred = _orient_prediction_matrix(pred, {4 + count, 5 + count})
        objectness = pred.shape[1] == 5 + count
    else:
        if (pred.shape[0] < pred.shape[1] and pred.shape[0] >= 4) or (pred.shape[1] < 5 and pred.shape[0] >= 5):
            pred = pred.T
        if pred.shape[1] < 4:
            raise ValueError("invalid_detection_shape")
        objectness = False
        count = pred.shape[1] - 4
    if pred.shape[1] < 4 + count or count <= 0:
        raise ValueError("invalid_detection_shape")
    cls_start = 5 if objectness else 4
    cls_scores = pred[:, cls_start : cls_start + count]
    if objectness:
        cls_scores = cls_scores * pred[:, 4:5]
    if len(pred) == 0:
        return []
    class_ids = np.argmax(cls_scores, axis=1)
    scores = cls_scores[np.arange(len(pred)), class_ids]
    keep = scores >= opts.confidence_threshold
    if not np.any(keep):
        return []
    boxes = pred[keep, :4]
    scores = scores[keep]
    class_ids = class_ids[keep]
    cx, cy, bw, bh = boxes[:, 0], boxes[:, 1], boxes[:, 2], boxes[:, 3]
    xyxy = np.stack([cx - bw / 2, cy - bh / 2, cx + bw / 2, cy + bh / 2], axis=1)
    final: list[dict[str, Any]] = []
    for cid in np.unique(class_ids):
        indices = np.where(class_ids == cid)[0]
        for local in _nms_xyxy(xyxy[indices], scores[indices], opts.iou_threshold, opts.max_detections):
            index = indices[local]
            x1 = max(0.0, min(float(orig_w), (float(xyxy[index, 0]) - pad_x) / scale))
            y1 = max(0.0, min(float(orig_h), (float(xyxy[index, 1]) - pad_y) / scale))
            x2 = max(0.0, min(float(orig_w), (float(xyxy[index, 2]) - pad_x) / scale))
            y2 = max(0.0, min(float(orig_h), (float(xyxy[index, 3]) - pad_y) / scale))
            if x2 <= x1 or y2 <= y1:
                continue
            class_id = int(cid)
            final.append({"class_id": class_id, "class_name": classes[class_id] if 0 <= class_id < len(classes) else str(class_id), "score": round(float(scores[index]), 4), "geometry": "bbox", "bbox": [round(x1, 2), round(y1, 2), round(x2 - x1, 2), round(y2 - y1, 2)]})
    final.sort(key=lambda item: item["score"], reverse=True)
    return final[: opts.max_detections]


def _onnx_target_size(input_shape: list[Any], requested: int) -> int:
    static = input_shape[2:4] if len(input_shape) == 4 else []
    if len(static) == 2 and all(isinstance(value, int) and value > 0 for value in static):
        height, width = int(static[0]), int(static[1])
        if height != width:
            raise ValueError("non_square_model_input")
        if requested > 0 and requested != height:
            raise ValueError("model_input_size_mismatch")
        return height
    return requested or 640


def _safe_inference_error(_: Exception) -> str:
    return "inference_failed"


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
        try:
            target_size = _onnx_target_size(inp.shape, req.model.input_size)
        except ValueError as exc:
            raise HTTPException(status_code=422, detail="invalid_model_input") from exc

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
                    outputs,
                    orig_w,
                    orig_h,
                    scale,
                    pad_x,
                    pad_y,
                    req.model.classes,
                    req.options,
                    req.model.task_type,
                    target_size,
                )
                results.append(
                    {
                        "item_id": img_ref.item_id,
                        "predictions": preds,
                        "latency_ms": round((time.perf_counter() - t0) * 1000, 2),
                    }
                )
            except Exception as exc:
                results.append({"item_id": img_ref.item_id, "predictions": [], "error": _safe_inference_error(exc)})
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
                    if req.model.task_type.strip().lower() == "yolo_seg" and getattr(r0, "masks", None) is not None:
                        polygons = getattr(r0.masks, "xy", []) or []
                        for index, polygon in enumerate(polygons):
                            if index >= len(preds):
                                break
                            points = np.asarray(polygon, dtype=np.float32).reshape(-1, 2)
                            if len(points) < 3:
                                continue
                            preds[index]["geometry"] = "polygon"
                            preds[index]["polygons"] = [[float(value) for point in points.tolist() for value in point]]
                results.append(
                    {
                        "item_id": img_ref.item_id,
                        "predictions": preds,
                        "latency_ms": round((time.perf_counter() - t0) * 1000, 2),
                    }
                )
            except Exception as exc:
                results.append({"item_id": img_ref.item_id, "predictions": [], "error": _safe_inference_error(exc)})

    return {"backend": backend, "device": device, "results": results}
