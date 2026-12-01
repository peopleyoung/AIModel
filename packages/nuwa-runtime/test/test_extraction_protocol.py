"""Durable extraction process protocol tests; no external model is contacted."""
import hashlib
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import uuid
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / "dist" / "local"
EXTRACTION_ID = str(uuid.UUID("00000000-0000-4000-8000-000000000011"))
WORKSPACE_ID = str(uuid.UUID("00000000-0000-4000-8000-000000000001"))
BUILD_ID = str(uuid.UUID("00000000-0000-4000-8000-000000000012"))
MATERIAL_ID = str(uuid.UUID("00000000-0000-4000-8000-000000000021"))
CONTENT = """维修工单包含编号和负责人，维修工单记录在系统中。
负责人可以分配给维修工单，负责人变更后产生事件。
"""
SOURCE_SHA = hashlib.sha256(CONTENT.encode()).hexdigest()
SOURCE_REF = f"{MATERIAL_ID}@1#{SOURCE_SHA}"
SOURCES = [{"id": SOURCE_REF, "name": "repair-process.txt", "content": CONTENT, "sha256": SOURCE_SHA,
            "material_type": "procedure", "code_nature": "not_code", "original_source": "Repair handbook", "source_version": "2026-12"}]
INPUT_DIGEST = hashlib.sha256(json.dumps(
    [{"material_id": MATERIAL_ID, "revision": 1, "sha256": SOURCE_SHA}],
    ensure_ascii=False, separators=(",", ":"),
).encode()).hexdigest()


def invoke(workspace, request):
    completed = subprocess.run(
        [str(DIST / ".venv/bin/python"), "-I", "-B", str(DIST / "extraction_worker.py"), workspace],
        input=json.dumps({
            "id": EXTRACTION_ID,
            "workspace_id": WORKSPACE_ID,
            "build_id": BUILD_ID,
            "operation_id": str(uuid.uuid4()),
            "input_digest": INPUT_DIGEST,
            "sources": SOURCES,
            **request,
        }),
        text=True,
        capture_output=True,
        timeout=30,
        cwd=workspace,
        env={"HOME": workspace, "LANG": "C.UTF-8", "SECRET_CANARY": "must-not-leak"},
    )
    if completed.returncode:
        raise AssertionError(completed.stderr)
    return json.loads(completed.stdout)


@unittest.skipUnless((DIST / "manifest.json").is_file(), "build the managed Nuwa component explicitly first")
class ExtractionProtocolTests(unittest.TestCase):
    def test_cancel_is_terminal_even_when_the_original_submit_is_retried(self):
        with tempfile.TemporaryDirectory() as workspace:
            invoke(workspace, {"action": "submit"})
            cancelled = invoke(workspace, {"action": "cancel"})
            self.assertEqual(cancelled["state"], "cancelled")
            for action in ("query", "submit", "build"):
                recovered = invoke(workspace, {"action": action})
                self.assertEqual(recovered["state"], "cancelled", action)
                self.assertEqual(recovered["cards"], [], action)

    def test_query_replays_a_persisted_answer_after_an_uncertain_call(self):
        with tempfile.TemporaryDirectory() as workspace:
            with mock.patch.object(sys, "argv", ["extraction_worker.py", workspace]):
                spec = importlib.util.spec_from_file_location(
                    "extraction_worker_test", ROOT / "src" / "extraction_worker.py")
                worker = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(worker)

            request = {
                "action": "query", "id": EXTRACTION_ID,
                "workspace_id": WORKSPACE_ID, "build_id": BUILD_ID,
                "operation_id": str(uuid.uuid4()), "input_digest": INPUT_DIGEST,
                "sources": SOURCES, "answer": {"card_id": "task-1", "revision": 1},
            }
            state = {"status": "waiting_for_answer"}
            ledger = object()

            def report(_request, _state, _action, rejected=False, answered_card_id=""):
                return {"state": "waiting_for_answer", "answered_card_id": answered_card_id}

            with mock.patch.object(worker, "_read_request", return_value=request), \
                    mock.patch.object(worker, "_load_state", return_value=state), \
                    mock.patch.object(worker, "_bind_state", return_value=state), \
                    mock.patch.object(worker, "_engine_modules", return_value=(None, object(), None, ledger, None, None, None, None)), \
                    mock.patch.object(worker, "_engine_prepared", return_value=True), \
                    mock.patch.object(worker, "_apply_answer") as apply_answer, \
                    mock.patch.object(worker, "_report", side_effect=report):
                result = worker.main()

            self.assertEqual(result["state"], "waiting_for_answer")
            self.assertEqual(result["answered_card_id"], "task-1")
            apply_answer.assert_called_once_with(request, state, ledger, request["answer"])

    def test_reports_only_real_stages_and_persists_engine_cards(self):
        with tempfile.TemporaryDirectory() as workspace:
            report = invoke(workspace, {"action": "submit"})
            stages = {stage["code"]: stage["state"] for stage in report["stages"]}
            self.assertEqual(report["state"], "waiting_for_answer")
            self.assertEqual(report["error_code"], "")
            self.assertEqual(stages["B1"], "completed")
            self.assertEqual(stages["B2"], "completed")
            self.assertEqual(stages["B3"], "completed")
            self.assertEqual([stages[f"B{i}"] for i in range(4, 7)], ["blocked", "pending", "pending"])
            self.assertEqual([stages[f"C{i}"] for i in range(1, 12)], ["pending"] * 11)
            self.assertNotIn("tokenizer_dependency_missing", report["gaps"])
            self.assertGreater(len(report["cards"]), 0)
            card = report["cards"][0]
            self.assertEqual(card["expect"]["type"], "object")
            self.assertIn("actions", card["expect"]["properties"])
            self.assertIn(SOURCE_REF, card["prompt"])
            self.assertIn("Repair handbook", card["prompt"])

            resumed = invoke(workspace, {"action": "query"})
            self.assertEqual(resumed["state"], "waiting_for_answer")
            self.assertEqual(resumed["input_digest"], INPUT_DIGEST)
            self.assertEqual(resumed["stages"], report["stages"])

    def test_semantic_answers_recover_without_skipping_unified_clarification(self):
        with tempfile.TemporaryDirectory() as workspace:
            report = invoke(workspace, {"action": "submit"})
            card = report["cards"][0]
            words = card["expect"]["properties"]["actions"]["items"]["properties"]["word"]["enum"]
            answer = {
                "card_id": card["id"], "revision": card["revision"],
                "input_digest": INPUT_DIGEST,
                "answer": {"actions": [{"word": word, "act": "keep", "reason": "S3: Source describes repair orders."} for word in words]},
                "reason": "The fixed procedure uses these business terms.",
                "evidence": [SOURCE_REF], "actor_id": WORKSPACE_ID,
                "created_at": "2026-12-02T00:00:00Z",
            }
            rejected = invoke(workspace, {"action": "answer", "answer": {**answer, "revision": card["revision"] + 1}})
            self.assertEqual(rejected["error_code"], "answer_rejected")
            self.assertEqual(rejected["cards"][0]["id"], card["id"])

            settled = invoke(workspace, {"action": "answer", "answer": answer})
            self.assertEqual(settled["answered_card_id"], card["id"])
            self.assertEqual(settled["state"], "waiting_for_answer")
            unified = settled["cards"][0]
            self.assertIn("fixes", unified["expect"]["properties"])
            self.assertNotEqual(unified["id"], card["id"])

            recovered = invoke(workspace, {"action": "query", "answer": answer})
            self.assertEqual(recovered["answered_card_id"], card["id"])
            self.assertEqual(recovered["cards"], settled["cards"])

            final = invoke(workspace, {"action": "answer", "answer": {
                **answer, "card_id": unified["id"], "revision": unified["revision"],
                "answer": {"fixes": []}, "reason": "No contradictory term decisions.",
            }})
            self.assertEqual(final["state"], "blocked")
            self.assertEqual(final["error_code"], "embedding_not_configured")
            self.assertEqual(final["cards"], [])
            stages = {stage["code"]: stage["state"] for stage in final["stages"]}
            self.assertEqual([stages[f"B{i}"] for i in range(1, 5)], ["completed"] * 4)
            self.assertEqual(stages["B5"], "blocked")
            built = invoke(workspace, {"action": "build"})
            self.assertEqual(built["error_code"], "embedding_not_configured")
            self.assertEqual(built["artifacts"], [])

    def test_extraction_identity_cannot_be_rebound_after_submit(self):
        with tempfile.TemporaryDirectory() as workspace:
            report = invoke(workspace, {"action": "submit"})
            changed = invoke(workspace, {
                "action": "query",
                "build_id": str(uuid.UUID("00000000-0000-4000-8000-000000000099")),
            })
            self.assertEqual(report["state"], "waiting_for_answer")
            self.assertEqual(changed["state"], "unknown")
            self.assertEqual(changed["error_code"], "extraction_identity_conflict")


if __name__ == "__main__":
    unittest.main()
