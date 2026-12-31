"""Offline YOLO training entrypoint with a narrow, deterministic contract."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any

ALLOWED_TASKS = {"yolo_detect", "yolo_seg"}
ALLOWED_MODELS = {"yolo11n", "yolo11s", "yolo11m", "yolo11l", "yolov8n", "yolov8s", "yolov8m", "yolov8l"}
ALLOWED_OPTIMIZERS = {"auto", "SGD", "Adam", "AdamW"}
ALLOWED_TOP_LEVEL = {"framework", "task_type", "model_spec", "pretrained", "pretrained_digest", "dataset_version_id", "base_model_version_id", "split", "hyperparameters", "resources"}
ALLOWED_HYPERPARAMETERS = {"epochs", "batch", "imgsz", "optimizer", "seed", "lr0", "lrf", "momentum", "weight_decay", "warmup_epochs", "patience", "workers", "amp", "cache", "freeze", "dropout"}
WEIGHT_NAME = {model: f"{model}.pt" for model in ALLOWED_MODELS}


def canonical_json(value: Any) -> bytes:
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")


def digest_bytes(value: bytes) -> str:
    return hashlib.sha256(value).hexdigest()


def file_digest(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def validate_recipe(recipe: dict[str, Any]) -> dict[str, Any]:
    unknown = set(recipe) - ALLOWED_TOP_LEVEL
    if unknown:
        raise ValueError("recipe_contains_unknown_fields")
    if recipe.get("framework") != "ultralytics" or recipe.get("task_type") not in ALLOWED_TASKS or recipe.get("model_spec") not in ALLOWED_MODELS:
        raise ValueError("recipe_framework_task_or_model_invalid")
    hyper = recipe.get("hyperparameters")
    if not isinstance(hyper, dict) or set(hyper) - ALLOWED_HYPERPARAMETERS:
        raise ValueError("recipe_hyperparameters_invalid")
    for field in ("epochs", "batch", "imgsz", "seed"):
        if not isinstance(hyper.get(field), int):
            raise ValueError("recipe_required_hyperparameter_missing")
    if hyper["epochs"] < 1 or hyper["epochs"] > 300 or hyper["batch"] < 1 or hyper["batch"] > 256 or hyper["imgsz"] not in {320, 416, 512, 640, 960, 1280} or hyper["seed"] < 0:
        raise ValueError("recipe_hyperparameters_out_of_range")
    if hyper.get("optimizer", "auto") not in ALLOWED_OPTIMIZERS:
        raise ValueError("recipe_optimizer_invalid")
    split = recipe.get("split")
    if not isinstance(split, dict) or set(split) - {"train", "val", "test", "seed"} or any(key not in split for key in ("train", "val", "test", "seed")):
        raise ValueError("recipe_split_invalid")
    if abs(float(split["train"]) + float(split["val"]) + float(split["test"]) - 1.0) > 1e-9 or int(split["seed"]) != hyper["seed"]:
        raise ValueError("recipe_split_seed_or_ratio_invalid")
    resources = recipe.get("resources")
    if not isinstance(resources, dict):
        raise ValueError("recipe_resources_invalid")
    device_type = resources.get("device_type", "gpu")
    gpu_count = resources.get("gpu_count", 0)
    if device_type not in {"gpu", "cpu"} or not isinstance(gpu_count, int) or isinstance(gpu_count, bool):
        raise ValueError("recipe_resources_invalid")
    if device_type == "gpu" and not 1 <= gpu_count <= 8:
        raise ValueError("recipe_resources_invalid")
    if device_type == "cpu":
        cpu_count = resources.get("cpu_count", 4)
        if gpu_count != 0 or not isinstance(cpu_count, int) or isinstance(cpu_count, bool) or not 1 <= cpu_count <= 64:
            raise ValueError("recipe_resources_invalid")
    return recipe


def cpu_count_for_recipe(recipe: dict[str, Any]) -> int | None:
    resources = recipe.get("resources")
    if not isinstance(resources, dict) or resources.get("device_type", "gpu") != "cpu":
        return None
    value = resources.get("cpu_count", 4)
    return value if isinstance(value, int) and not isinstance(value, bool) else 4


def configure_cpu_environment(recipe: dict[str, Any]) -> int | None:
    cpu_count = cpu_count_for_recipe(recipe)
    if cpu_count is None:
        return None
    for name in ("OMP_NUM_THREADS", "MKL_NUM_THREADS", "OPENBLAS_NUM_THREADS", "NUMEXPR_NUM_THREADS"):
        os.environ[name] = str(cpu_count)
    return cpu_count


def load_pretrained_weight(recipe: dict[str, Any], weights_dir: Path, manifest_path: Path | None = None) -> Path | None:
    if not recipe.get("pretrained", True):
        return None
    if os.environ.get("TRAINING_ALLOW_NETWORK", "false").lower() == "true":
        raise ValueError("network_training_is_not_supported")
    manifest_path = manifest_path or weights_dir / "PRETRAINED_WEIGHTS_MANIFEST.json"
    if not manifest_path.is_file():
        raise FileNotFoundError("pretrained_weight_unavailable")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    wanted = recipe.get("model_spec")
    task_type = recipe.get("task_type")
    entries = manifest.get("weights", manifest) if isinstance(manifest, dict) else manifest
    if task_type == "yolo_seg":
        entry = next((item for item in entries if item.get("model_spec") == wanted + "-seg"), None)
        if entry is None:
            entry = next((item for item in entries if item.get("model_spec") == wanted and item.get("task_type") == "yolo_seg"), None)
    else:
        entry = next((item for item in entries if item.get("model_spec") == wanted and item.get("task_type") in {None, "", "yolo_detect"}), None)
    if not isinstance(entry, dict) or not isinstance(entry.get("relative_path"), str) or not isinstance(entry.get("sha256"), str):
        raise FileNotFoundError("pretrained_weight_unavailable")
    weight = (weights_dir / entry["relative_path"]).resolve()
    if weights_dir.resolve() not in weight.parents or not weight.is_file() or file_digest(weight) != entry["sha256"]:
        raise FileNotFoundError("pretrained_weight_unavailable")
    if recipe.get("pretrained_digest") and recipe["pretrained_digest"] != entry["sha256"]:
        raise ValueError("pretrained_weight_digest_mismatch")
    return weight


def load_split_manifest(path: Path) -> tuple[dict[str, Any], str]:
    if not path.is_file():
        raise FileNotFoundError("split_manifest_missing")
    raw = path.read_bytes()
    manifest = json.loads(raw)
    if not isinstance(manifest, dict) or not isinstance(manifest.get("files"), list):
        raise ValueError("split_manifest_invalid")
    for item in manifest["files"]:
        if not isinstance(item, dict) or item.get("split") not in {"train", "val", "test"} or not isinstance(item.get("rel_path"), str) or not item["rel_path"]:
            raise ValueError("split_manifest_file_invalid")
    declared = manifest.get("split_manifest_digest")
    if not isinstance(declared, str) or len(declared) != 64 or any(char not in "0123456789abcdefABCDEF" for char in declared):
        raise ValueError("split_manifest_digest_invalid")
    return manifest, declared.lower()


def build_training_command(recipe: dict[str, Any], data_yaml: Path, output_dir: Path, device_indices: list[int], entrypoint: Path | None = None) -> list[str]:
    hyper = recipe["hyperparameters"]
    command = [sys.executable, str(entrypoint or Path(__file__)), "--recipe", "${RECIPE_PATH}", "--data-yaml", str(data_yaml), "--output-dir", str(output_dir), "--run-training"]
    device = "cpu" if cpu_count_for_recipe(recipe) is not None else ",".join(str(index) for index in device_indices)
    command += ["--device", device]
    command += ["--epochs", str(hyper["epochs"]), "--batch", str(hyper["batch"]), "--imgsz", str(hyper["imgsz"]), "--seed", str(hyper["seed"])]
    return command


def build_ddp_command(recipe: dict[str, Any], data_yaml: Path, output_dir: Path, device_count: int) -> list[str]:
    if cpu_count_for_recipe(recipe) is not None:
        return build_training_command(recipe, data_yaml, output_dir, [], entrypoint=Path(__file__))
    if device_count < 2:
        return build_training_command(recipe, data_yaml, output_dir, [0])
    return ["torchrun", f"--nproc_per_node={device_count}", str(Path(__file__))] + build_training_command(recipe, data_yaml, output_dir, list(range(device_count)))[2:]


def report_outputs(output_dir: Path, recipe: dict[str, Any], split_digest: str, status: str, metrics: dict[str, float] | None = None, recipe_digest: str | None = None) -> dict[str, Any]:
    declared = [Path("weights/best.pt"), Path("weights/best.onnx"), Path("metadata/labels.json"), Path("metadata/model_metadata.json"), Path("metrics/metrics.json")]
    outputs: list[dict[str, Any]] = []
    for relative in declared:
        path = output_dir / relative
        if path.is_file():
            outputs.append({"relative_path": relative.as_posix(), "size": path.stat().st_size, "sha256": file_digest(path), "role": "weights" if relative.name == "best.onnx" else "source_weights" if relative.suffix == ".pt" else "metadata" if relative.parts[0] == "metadata" else "metrics"})
    code_path = Path(__file__)
    report = {
        "schema_version": 1,
        "job_id": os.environ.get("TRAINING_JOB_ID", "offline-dry-run"),
        "status": "succeeded" if status in {"succeeded", "dry_run"} else status,
        "recipe_digest": recipe_digest or os.environ.get("RECIPE_DIGEST") or digest_bytes(canonical_json(recipe)),
        "dataset_manifest_digest": os.environ.get("DATASET_MANIFEST_DIGEST", digest_bytes(b"offline-dataset")),
        "split_manifest_digest": split_digest,
        "model_spec": recipe["model_spec"],
        "task_type": recipe["task_type"],
        "code_sha256": os.environ.get("TRAINING_CODE_SHA256", file_digest(code_path)),
        "environment_sha256": os.environ.get("TRAINING_ENVIRONMENT_SHA256", digest_bytes(b"training-image")),
        "protocol": "training-worker-v1",
        "device": os.environ.get("TRAINING_DEVICE", "cpu"),
        "metrics": metrics or {},
        "outputs": outputs,
    }
    report_path = output_dir / "TRAINING_REPORT.json"
    report_path.write_bytes(canonical_json(report) + b"\n")
    return report


def run_training(args: argparse.Namespace) -> int:
    recipe = validate_recipe(json.loads(args.recipe.read_text(encoding="utf-8")))
    cpu_count = configure_cpu_environment(recipe)
    split_manifest, split_digest = load_split_manifest(args.split_manifest)
    expected_recipe_digest = os.environ.get("RECIPE_DIGEST", "").strip()
    if not expected_recipe_digest or len(expected_recipe_digest) != 64 or any(char not in "0123456789abcdefABCDEF" for char in expected_recipe_digest):
        raise ValueError("recipe_digest_invalid")
    weight = load_pretrained_weight(recipe, args.weights_dir, args.weights_manifest)
    if "LOCAL_RANK" not in os.environ and args.output_dir.exists():
        for child in args.output_dir.iterdir():
            if child.is_dir():
                shutil.rmtree(child)
            else:
                child.unlink()
    if "LOCAL_RANK" not in os.environ:
        args.output_dir.mkdir(parents=True, exist_ok=True)
    if args.dry_run:
        report_outputs(args.output_dir, recipe, split_digest, "dry_run", recipe_digest=expected_recipe_digest or None)
        return 0
    try:
        if cpu_count is not None:
            import torch

            torch.set_num_threads(cpu_count)
            torch.set_num_interop_threads(max(1, min(4, cpu_count)))
        from ultralytics import YOLO
    except ImportError as exc:
        raise RuntimeError("training_backend_unavailable") from exc
    device_indices = [part.strip() for part in args.device.split(",") if part.strip()]
    if len(device_indices) > 1 and "LOCAL_RANK" not in os.environ:
        command = ["torchrun", f"--nproc_per_node={len(device_indices)}", str(Path(__file__)), "--recipe", str(args.recipe), "--split-manifest", str(args.split_manifest), "--data-yaml", str(args.data_yaml), "--output-dir", str(args.output_dir), "--weights-dir", str(args.weights_dir), "--device", args.device, "--run-training"]
        if args.weights_manifest:
            command += ["--weights-manifest", str(args.weights_manifest)]
        completed = subprocess.run(command, check=False)
        return completed.returncode
    model_name = recipe["model_spec"] + ("-seg" if recipe["task_type"] == "yolo_seg" else "")
    model = YOLO(str(weight) if weight else model_name + ".yaml")
    work_dir = Path(tempfile.mkdtemp(prefix="train-work-", dir="/tmp"))
    try:
        def on_epoch_end(trainer: Any) -> None:
            if os.environ.get("RANK", "0") != "0":
                return
            values = getattr(trainer, "metrics", {}) or {}
            if not isinstance(values, dict):
                return
            epoch = int(getattr(trainer, "epoch", -1)) + 1
            for index, (name, value) in enumerate(sorted(values.items())):
                normalized = normalize_metric_key(str(name))
                if normalized is None or not isinstance(value, (int, float)):
                    continue
                print(json.dumps({"sequence": epoch * 100 + index + 1, "epoch": epoch, "step": 0, "split": "val", "metric_name": normalized, "metric_value": float(value), "unit": "ratio"}, separators=(",", ":")), flush=True)

        model.add_callback("on_fit_epoch_end", on_epoch_end)
        results = model.train(data=str(args.data_yaml), project=str(work_dir), name="run", exist_ok=True, device=os.environ.get("LOCAL_RANK", args.device), **recipe["hyperparameters"])
        trained = work_dir / "run" / "weights" / "best.pt"
        if os.environ.get("RANK", "0") not in {"", "0"} or os.environ.get("LOCAL_RANK", "0") not in {"", "0"}:
            return 0
        if not trained.is_file():
            raise RuntimeError("best_weights_missing")
        weights_dir = args.output_dir / "weights"
        weights_dir.mkdir(parents=True, exist_ok=True)
        best_pt = weights_dir / "best.pt"
        shutil.copy2(trained, best_pt)
        onnx_path = weights_dir / "best.onnx"
        exported_model = YOLO(str(best_pt))
        exported = exported_model.export(format="onnx", imgsz=recipe["hyperparameters"]["imgsz"], opset=17, simplify=False)
        exported_path = Path(str(exported))
        if exported_path != onnx_path:
            shutil.copy2(exported_path, onnx_path)
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)
    if not onnx_path.is_file():
        raise RuntimeError("onnx_export_missing")
    metadata_dir = args.output_dir / "metadata"
    metrics_dir = args.output_dir / "metrics"
    metadata_dir.mkdir(parents=True, exist_ok=True)
    metrics_dir.mkdir(parents=True, exist_ok=True)
    names = getattr(exported_model, "names", None) or {}
    classes = [names[key] for key in sorted(names)] if isinstance(names, dict) else list(names)
    if not classes:
        classes = split_manifest.get("classes", [])
    metrics = {}
    raw_metrics = getattr(results, "results_dict", None)
    if isinstance(raw_metrics, dict):
        metrics = {str(key): float(value) for key, value in raw_metrics.items() if isinstance(value, (int, float))}
    metrics.update(normalize_metrics(metrics))
    (metadata_dir / "labels.json").write_bytes(canonical_json({"classes": classes}) + b"\n")
    (metadata_dir / "model_metadata.json").write_bytes(canonical_json({"framework": "ultralytics", "format": "onnx", "task_type": recipe["task_type"], "input_size": recipe["hyperparameters"]["imgsz"], "classes": classes}) + b"\n")
    (metrics_dir / "metrics.json").write_bytes(canonical_json(metrics) + b"\n")
    report_outputs(args.output_dir, recipe, split_digest, "succeeded", metrics, expected_recipe_digest or None)
    return 0


def normalize_metric_key(raw: str) -> str | None:
    key = raw.strip().lower().replace("metrics/", "").replace(" ", "")
    aliases = {
        "map50-95(b)": "map50_95", "map50-95": "map50_95", "map50_95": "map50_95",
        "map50(b)": "map50", "map50": "map50", "map50-95(m)": "mask_map50_95",
        "map50(m)": "mask_map50", "precision(b)": "precision", "precision(m)": "precision",
        "precision": "precision", "recall(b)": "recall", "recall(m)": "recall", "recall": "recall",
    }
    return aliases.get(key)


def normalize_metrics(metrics: dict[str, float]) -> dict[str, float]:
    normalized: dict[str, float] = {}
    for key, value in metrics.items():
        target = normalize_metric_key(key)
        if target is not None:
            normalized[target] = float(value)
    return normalized


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser()
    parser.add_argument("--recipe", type=Path, required=True)
    parser.add_argument("--split-manifest", type=Path, required=True)
    parser.add_argument("--data-yaml", type=Path, required=True)
    parser.add_argument("--output-dir", type=Path, required=True)
    parser.add_argument("--weights-dir", type=Path, default=Path(os.environ.get("TRAINING_PRETRAINED_DIR", "/var/lib/aimodel/training/pretrained")))
    parser.add_argument("--weights-manifest", type=Path)
    parser.add_argument("--device", default="0")
    parser.add_argument("--epochs", type=int)
    parser.add_argument("--batch", type=int)
    parser.add_argument("--imgsz", type=int)
    parser.add_argument("--seed", type=int)
    parser.add_argument("--run-training", action="store_true")
    parser.add_argument("--dry-run", action="store_true")
    return parser.parse_args(argv)


if __name__ == "__main__":
    try:
        raise SystemExit(run_training(parse_args()))
    except Exception as error:
        print(json.dumps({"error_code": str(error) or "training_failed"}, sort_keys=True), file=sys.stderr)
        raise SystemExit(1)
