import hashlib
import json
import tempfile
import unittest
import os
import sys
import types
from unittest.mock import patch
from pathlib import Path

from entrypoint import build_ddp_command, configure_cpu_environment, load_pretrained_weight, load_split_manifest, normalize_metrics, parse_args, report_outputs, run_training, validate_recipe


def recipe():
    return {
        "framework": "ultralytics",
        "task_type": "yolo_seg",
        "model_spec": "yolo11n",
        "pretrained": True,
        "split": {"train": 0.8, "val": 0.1, "test": 0.1, "seed": 7},
        "hyperparameters": {"epochs": 2, "batch": 4, "imgsz": 640, "optimizer": "AdamW", "seed": 7},
        "resources": {"gpu_count": 2, "timeout_seconds": 600},
    }


class TrainingImageTests(unittest.TestCase):
    def test_recipe_rejects_unknown_fields(self):
        value = recipe()
        value["shell"] = "unsafe"
        with self.assertRaises(ValueError):
            validate_recipe(value)

    def test_cpu_recipe_is_valid_without_gpu_allocation(self):
        value = recipe()
        value["resources"] = {"device_type": "cpu", "gpu_count": 0, "cpu_count": 4, "timeout_seconds": 600}
        self.assertIs(validate_recipe(value), value)

    def test_cpu_recipe_rejects_gpu_allocation(self):
        value = recipe()
        value["resources"] = {"device_type": "cpu", "gpu_count": 1, "cpu_count": 4, "timeout_seconds": 600}
        with self.assertRaisesRegex(ValueError, "recipe_resources_invalid"):
            validate_recipe(value)

    def test_cpu_recipe_configures_thread_environment(self):
        value = recipe()
        value["resources"] = {"device_type": "cpu", "gpu_count": 0, "cpu_count": 6, "timeout_seconds": 600}
        with patch.dict(os.environ, {}, clear=True):
            self.assertEqual(configure_cpu_environment(value), 6)
            for name in ("OMP_NUM_THREADS", "MKL_NUM_THREADS", "OPENBLAS_NUM_THREADS", "NUMEXPR_NUM_THREADS"):
                self.assertEqual(os.environ[name], "6")

    def test_cpu_recipe_does_not_build_ddp_command(self):
        value = recipe()
        value["resources"] = {"device_type": "cpu", "gpu_count": 0, "cpu_count": 4, "timeout_seconds": 600}
        command = build_ddp_command(value, Path("data.yaml"), Path("out"), 4)
        self.assertNotIn("torchrun", command)
        self.assertIn("--device", command)
        self.assertEqual(command[command.index("--device") + 1], "cpu")

    def test_split_manifest_uses_declared_control_plane_digest(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "split_manifest.json"
            path.write_text(json.dumps({"split_manifest_digest": "A" * 64, "files": [{"rel_path": "a.jpg", "split": "train"}]}), encoding="utf-8")
            first = load_split_manifest(path)[1]
            second = load_split_manifest(path)[1]
            self.assertEqual(first, "a" * 64)
            self.assertEqual(second, first)

    def test_split_manifest_without_control_plane_digest_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "split_manifest.json"
            path.write_text(json.dumps({"files": [{"rel_path": "a.jpg", "split": "train"}]}), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "split_manifest_digest_invalid"):
                load_split_manifest(path)

    def test_ddp_command(self):
        command = build_ddp_command(recipe(), Path("data.yaml"), Path("out"), 2)
        self.assertEqual(command[:2], ["torchrun", "--nproc_per_node=2"])

    def test_offline_weight_digest(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            weight = root / "yolo11n.pt"
            weight.write_bytes(b"offline")
            digest = hashlib.sha256(b"offline").hexdigest()
            manifest = root / "manifest.json"
            manifest.write_text(json.dumps({"weights": [{"model_spec": "yolo11n", "task_type": "yolo_seg", "relative_path": "yolo11n.pt", "sha256": digest}]}), encoding="utf-8")
            self.assertEqual(load_pretrained_weight(recipe(), root, manifest), weight)

    def test_segmentation_weight_does_not_match_detection_entry(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            detect = root / "detect.pt"
            detect.write_bytes(b"detect")
            seg = root / "seg.pt"
            seg.write_bytes(b"seg")
            manifest = root / "manifest.json"
            manifest.write_text(json.dumps({"weights": [
                {"model_spec": "yolo11n", "relative_path": "detect.pt", "sha256": hashlib.sha256(b"detect").hexdigest()},
                {"model_spec": "yolo11n-seg", "relative_path": "seg.pt", "sha256": hashlib.sha256(b"seg").hexdigest()},
            ]}), encoding="utf-8")
            self.assertEqual(load_pretrained_weight(recipe(), root, manifest), seg)

    def test_metrics_map_to_model_selector_keys(self):
        metrics = normalize_metrics({"metrics/mAP50-95(B)": 0.7, "metrics/mAP50(B)": 0.8, "metrics/mAP50-95(M)": 0.6, "metrics/mAP50(M)": 0.65, "metrics/precision(B)": 0.9, "metrics/recall(B)": 0.85})
        self.assertEqual(metrics, {"map50_95": 0.7, "map50": 0.8, "mask_map50_95": 0.6, "mask_map50": 0.65, "precision": 0.9, "recall": 0.85})

    def test_report_schema_declares_hashed_weights_and_metrics(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            weights = output / "weights" / "best.onnx"
            weights.parent.mkdir()
            weights.write_bytes(b"onnx")
            metrics_path = output / "metrics" / "metrics.json"
            metrics_path.parent.mkdir()
            metrics_path.write_text("{}", encoding="utf-8")
            report = report_outputs(output, recipe(), "a" * 64, "succeeded", {"map50_95": 0.7}, "b" * 64)
            required = {"schema_version", "job_id", "status", "recipe_digest", "dataset_manifest_digest", "split_manifest_digest", "model_spec", "task_type", "code_sha256", "environment_sha256", "protocol", "device", "metrics", "outputs"}
            self.assertEqual(set(report), required)
            declared_weights = next(item for item in report["outputs"] if item["relative_path"] == "weights/best.onnx")
            self.assertEqual(declared_weights["role"], "weights")
            self.assertEqual(declared_weights["size"], 4)
            self.assertEqual(declared_weights["sha256"], hashlib.sha256(b"onnx").hexdigest())
            self.assertTrue((output / "TRAINING_REPORT.json").is_file())

    def test_nonzero_ddp_rank_without_best_weights_returns_without_clearing_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            recipe_path = root / "recipe.json"
            value = recipe()
            value["pretrained"] = False
            recipe_raw = json.dumps(value, separators=(",", ":")).encode("utf-8")
            recipe_path.write_bytes(recipe_raw)
            split_path = root / "split_manifest.json"
            split_path.write_text(json.dumps({"split_manifest_digest": "a" * 64, "files": [{"rel_path": "a.jpg", "split": "train"}], "classes": ["class"]}), encoding="utf-8")
            output = root / "output"
            output.mkdir()
            marker = output / "keep.txt"
            marker.write_text("preserve", encoding="utf-8")

            class FakeYOLO:
                def __init__(self, _source): self.callbacks = []
                def add_callback(self, event, callback): self.callbacks.append((event, callback))
                def train(self, **_kwargs): return types.SimpleNamespace(results_dict={})

            fake_module = types.SimpleNamespace(YOLO=FakeYOLO)
            args = parse_args(["--recipe", str(recipe_path), "--split-manifest", str(split_path), "--data-yaml", str(root / "data.yaml"), "--output-dir", str(output), "--device", "0,1", "--run-training"])
            digest = hashlib.sha256(recipe_raw).hexdigest()
            with patch.dict(sys.modules, {"ultralytics": fake_module}), patch.dict(os.environ, {"RANK": "1", "LOCAL_RANK": "1", "RECIPE_DIGEST": digest}):
                self.assertEqual(run_training(args), 0)
            self.assertEqual(marker.read_text(encoding="utf-8"), "preserve")

    def test_recipe_digest_is_required_and_published(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            recipe_path = root / "recipe.json"
            value = recipe()
            value["pretrained"] = False
            recipe_path.write_text(json.dumps(value), encoding="utf-8")
            split_path = root / "split_manifest.json"
            split_path.write_text(json.dumps({"split_manifest_digest": "a" * 64, "files": [{"rel_path": "a.jpg", "split": "train"}]}), encoding="utf-8")
            args = parse_args(["--recipe", str(recipe_path), "--split-manifest", str(split_path), "--data-yaml", str(root / "data.yaml"), "--output-dir", str(root / "output"), "--dry-run"])
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("RECIPE_DIGEST", None)
                with self.assertRaisesRegex(ValueError, "recipe_digest_invalid"):
                    run_training(args)
            with patch.dict(os.environ, {"RECIPE_DIGEST": "b" * 64}):
                self.assertEqual(run_training(args), 0)
            report = json.loads((root / "output" / "TRAINING_REPORT.json").read_text(encoding="utf-8"))
            self.assertEqual(report["recipe_digest"], "b" * 64)


if __name__ == "__main__":
    unittest.main()
