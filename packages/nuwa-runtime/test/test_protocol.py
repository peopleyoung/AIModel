"""Public JSON process protocol tests; no model or private account is used."""
import json
import hashlib
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / "dist" / "local"
IDENTITY = {"workspace_id": "00000000-0000-4000-8000-000000000001", "task_id": "task-one"}


def invoke(workspace, request):
    completed = subprocess.run(
        [str(DIST / ".venv/bin/python"), "-I", "-B", str(DIST / "worker.py"), workspace],
        input=json.dumps({**IDENTITY, **request}), text=True, capture_output=True, timeout=30,
        env={"HOME": workspace, "LANG": "C.UTF-8", "SECRET_CANARY": "must-not-leak"},
    )
    if completed.returncode:
        raise AssertionError(completed.stderr)
    return json.loads(completed.stdout)

@unittest.skipUnless((DIST / "manifest.json").is_file(), "build the managed Nuwa component explicitly first")
class ProbeProtocolTests(unittest.TestCase):
    def test_missing_embedding_is_an_explicit_capability_gap(self):
        with tempfile.TemporaryDirectory() as workspace:
            completed = subprocess.run(
                [str(DIST / ".venv/bin/python"), "-I", "-B", str(DIST / "worker.py"), workspace],
                input=json.dumps({"action": "start", "workspace_id": "00000000-0000-4000-8000-000000000001", "task_id": "task-one"}),
                text=True, capture_output=True, timeout=30,
                env={"HOME": workspace, "LANG": "C.UTF-8"},
            )
            self.assertEqual(completed.returncode, 0, completed.stderr)
            report = json.loads(completed.stdout)
            self.assertEqual(report["status"], "blocked")
            self.assertEqual(report["error"], "embedding_not_configured")
            self.assertFalse(report["production_enabled"])

    def test_host_answers_an_engine_card_and_gets_nine_candidate_files(self):
        with tempfile.TemporaryDirectory() as workspace:
            started = invoke(workspace, {"action": "start", "synthetic": True})
            self.assertEqual(started["status"], "waiting_for_answer")
            card = started["tasks"][0]
            self.assertIn("维修工单", card["prompt"])
            self.assertIn("objects", card["expect"]["properties"])
            answer = json.loads((ROOT / "test/fixtures/answer.json").read_text())
            settled = invoke(workspace, {"action": "answer", "card_id": card["task_id"], "answer": answer, "reason": "Fixed repair-order procedure."})
            self.assertEqual(settled["status"], "answered")
            built = invoke(workspace, {"action": "build"})
            self.assertEqual(built["status"], "candidate_ready")
            files = {item["name"]: item for item in built["artifacts"]}
            self.assertEqual(len(files), 9)
            self.assertIn("RepairOrder", files["m1-object-model.yaml"]["content"])
            self.assertIn("assign_owner", files["m2-behavior-model.yaml"]["content"])
            self.assertIn("OwnerAssigned", files["me-event-model.yaml"]["content"])
            self.assertFalse(built["production_enabled"])
            self.assertFalse(built["capabilities"]["rule_execution"])
            self.assertNotIn("must-not-leak", json.dumps(built))
            for file in files.values():
                self.assertEqual(file["sha256"], hashlib.sha256(file["content"].encode()).hexdigest())
                self.assertNotIn("三闸签字", file["content"])
            self.assertEqual(invoke(workspace, {"action": "build"}), built)
            self.assertEqual(invoke(workspace, {"action": "report"}), built)

    def test_conflicting_answers_and_cross_workspace_access_are_rejected(self):
        with tempfile.TemporaryDirectory() as workspace:
            card = invoke(workspace, {"action": "start", "synthetic": True})["tasks"][0]
            answer = json.loads((ROOT / "test/fixtures/answer.json").read_text())
            request = {"action": "answer", "card_id": card["task_id"], "answer": answer, "reason": "Fixture"}
            self.assertEqual(invoke(workspace, {**request, "card_id": "unknown"})["error"], "unknown_or_stale_card")
            self.assertEqual(invoke(workspace, request)["status"], "answered")
            self.assertEqual(invoke(workspace, request)["status"], "answered")
            answer["objects"][0]["en_name"] = "DifferentOrder"
            self.assertEqual(invoke(workspace, request)["error"], "answer_conflict")
            other = invoke(workspace, {"action": "report", "workspace_id": "00000000-0000-4000-8000-000000000002"})
            self.assertEqual(other["error"], "scope_mismatch")

    def test_input_paths_code_and_broken_references_never_produce_a_candidate(self):
        with tempfile.TemporaryDirectory() as workspace:
            self.assertEqual(invoke(workspace, {"action": "start", "synthetic": True, "path": "/etc/passwd"})["status"], "failed")
            card = invoke(workspace, {"action": "start", "synthetic": True})["tasks"][0]
            answer = json.loads((ROOT / "test/fixtures/answer.json").read_text())
            request = {"action": "answer", "card_id": card["task_id"], "answer": answer, "reason": "Fixture"}
            answer["behaviors"][0]["implementation"] = [{"command": "env"}]
            self.assertEqual(invoke(workspace, request)["error"], "invalid_structured_answer")
            del answer["behaviors"][0]["implementation"]
            answer["attributes"][0]["object"] = "未声明对象"
            self.assertEqual(invoke(workspace, request)["error"], "invalid_answer_reference")
            self.assertEqual(invoke(workspace, {"action": "build"})["status"], "waiting_for_answer")

if __name__ == "__main__":
    unittest.main()
