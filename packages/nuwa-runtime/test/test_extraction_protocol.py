"""Durable extraction process protocol tests; no external model is contacted."""
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
import uuid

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


def prepare_vectors(workspace, config):
    report = invoke(workspace, {"action": "submit", "embedding_config": config})
    for field in ("actions", "fixes"):
        card = report["cards"][0]
        rows = [] if field == "fixes" else [
            {"word": word, "act": "keep", "reason": "S3: Repair procedure term."}
            for word in card["expect"]["properties"][field]["items"]["properties"]["word"]["enum"]]
        report = invoke(workspace, {"action": "answer", "embedding_config": config, "answer": {
            "card_id": card["id"], "revision": card["revision"], "input_digest": INPUT_DIGEST,
            "answer": {field: rows}, "reason": "Confirmed against the fixed procedure.",
            "evidence": [SOURCE_REF], "actor_id": WORKSPACE_ID, "created_at": "2026-12-02T00:00:00Z",
        }})
    return report


def finish_preparation(workspace):
    config = {"model": "test-semantic", "revision": "r1", "gateway_id": "b" * 64}
    report = prepare_vectors(workspace, config)
    job = report["embedding_request"]
    receipt = {key: value for key, value in job.items() if key not in {"terms", "cancel"}}
    receipt.update(state="succeeded", data=[
        {"index": i, "embedding": [1.0, 0.8 + i * 0.001, 0.2]}
        for i in range(len(job["terms"]))])
    return invoke(workspace, {"action": "query", "embedding_config": config, "embedding_result": receipt})


@unittest.skipUnless((DIST / "manifest.json").is_file(), "build the managed Nuwa component explicitly first")
class ExtractionProtocolTests(unittest.TestCase):
    def test_query_recovers_a_journaled_approval_after_partial_native_writes(self):
        with tempfile.TemporaryDirectory() as workspace:
            finish_preparation(workspace)
            report = invoke(workspace, {"action": "build"})
            card = report["cards"][0]
            answer = {"card_id": card["id"], "revision": card["revision"], "input_digest": INPUT_DIGEST,
                      "reason": "Reviewed the exact C1 terms.", "evidence": [SOURCE_REF],
                      "actor_id": WORKSPACE_ID, "actor_kind": "member", "created_at": "2026-12-02T00:00:00Z",
                      "answer": card["expect"]["default"]}
            state_path = Path(workspace) / "extraction.json"
            state = json.loads(state_path.read_text())
            state["construction"]["accepted"] = answer
            state_path.write_text(json.dumps(state))
            # Simulate interruption after the durable journal, during a native rewrite.
            names_path = Path(workspace) / ".workbench/names.jsonl"
            names_path.write_text('{"partial":')
            recovered = invoke(workspace, {"action": "query", "answer": answer})
            self.assertEqual(recovered["answered_card_id"], card["id"])
            self.assertEqual(recovered["stages"][6]["state"], "completed")
            rows = [json.loads(line) for line in names_path.read_text().splitlines()]
            self.assertTrue(rows)
            self.assertTrue(all(row["signed_by"] == WORKSPACE_ID for row in rows))
            decisions_path = Path(workspace) / ".workbench/decisions.json"
            decisions = [json.loads(line) for line in decisions_path.read_text().splitlines()]
            self.assertEqual(sum(row.get("card_id") == card["id"] for row in decisions), 1)

    def test_human_review_rejects_malformed_rows_and_unknown_anchors_before_journaling(self):
        with tempfile.TemporaryDirectory() as workspace:
            finish_preparation(workspace)
            report = invoke(workspace, {"action": "build"})
            card = report["cards"][0]
            template = card["expect"]["default"]
            for row in ({"name": {"unexpected": "object"}, "source": "簇:C1"},
                        {"name": "维修工单", "source": "簇:C999999"},
                        {"name": "维修工单", "source": "材料:MAT-MC0000000000-001#P019999"}):
                answer = {"card_id": card["id"], "revision": card["revision"], "input_digest": INPUT_DIGEST,
                          "reason": "Reviewing the fixed source.", "evidence": [SOURCE_REF],
                          "actor_id": WORKSPACE_ID, "actor_kind": "member", "created_at": "2026-12-02T00:00:00Z",
                          "answer": {**template, "ledgers": {"names.jsonl": [row]}}}
                refused = invoke(workspace, {"action": "answer", "answer": answer})
                self.assertEqual(refused["error_code"], "answer_rejected", refused)
                self.assertEqual(refused["cards"], report["cards"])
                saved = json.loads((Path(workspace) / "extraction.json").read_text())
                self.assertNotIn("accepted", saved["construction"])

    def test_rejected_review_replays_exactly_and_cancel_is_terminal_during_construction(self):
        with tempfile.TemporaryDirectory() as workspace:
            finish_preparation(workspace)
            report = invoke(workspace, {"action": "build"})
            card = report["cards"][0]
            answer = {"card_id": card["id"], "revision": card["revision"], "input_digest": INPUT_DIGEST,
                      "reason": "The source needs correction before construction can continue.", "evidence": [SOURCE_REF],
                      "actor_id": WORKSPACE_ID, "actor_kind": "member", "created_at": "2026-12-02T00:00:00Z",
                      "answer": {**card["expect"]["default"], "approve": False}}
            rejected = invoke(workspace, {"action": "answer", "answer": answer})
            self.assertEqual(rejected["error_code"], "construction_review_rejected")
            recovered = invoke(workspace, {"action": "query", "answer": answer})
            self.assertEqual(recovered["answered_card_id"], card["id"], recovered)
            self.assertEqual(recovered["state"], "blocked")
            self.assertEqual(recovered["error_code"], "construction_review_rejected")
            self.assertEqual(recovered["stages"][6]["state"], "blocked")
            invoke(workspace, {"action": "cancel"})
            for action in ("query", "submit", "build", "answer"):
                cancelled = invoke(workspace, {"action": action, "answer": answer})
                self.assertEqual(cancelled["state"], "cancelled")
                self.assertEqual(cancelled["cards"], [])
                self.assertEqual(cancelled["artifacts"], [])

    def test_build_persists_real_c1_and_requires_human_confirmation(self):
        with tempfile.TemporaryDirectory() as workspace:
            ready = finish_preparation(workspace)
            self.assertEqual(ready["state"], "answered")
            built = invoke(workspace, {"action": "build"})
            self.assertEqual(built["state"], "waiting_for_answer")
            self.assertEqual(built["cards"][0]["kind"], "human_review")
            self.assertEqual(built["stages"][6], {"code": "C1", "state": "blocked"})
            self.assertEqual([s["state"] for s in built["stages"][7:]], ["pending"] * 10)
            recovered = invoke(workspace, {"action": "query"})
            self.assertEqual(recovered["cards"], built["cards"])
            self.assertEqual(recovered["artifacts"], [])

    def test_construction_review_rejects_agent_and_stale_content_and_replays_human_decision(self):
        with tempfile.TemporaryDirectory() as workspace:
            finish_preparation(workspace)
            report = invoke(workspace, {"action": "build"})
            card = report["cards"][0]
            content = json.JSONDecoder().raw_decode(card["prompt"].split("\n", 1)[1])[0]
            answer = {"card_id": card["id"], "revision": card["revision"], "input_digest": INPUT_DIGEST,
                      "reason": "Reviewed the fixed source and C1 names.", "evidence": [SOURCE_REF],
                      "actor_id": WORKSPACE_ID, "actor_kind": "task", "created_at": "2026-12-02T00:00:00Z",
                      "answer": {"digest": card["expect"]["properties"]["digest"]["const"], "approve": True,
                                 "ledgers": content["ledgers"], "resolutions": {}}}
            refused = invoke(workspace, {"action": "answer", "answer": answer})
            self.assertEqual(refused["error_code"], "answer_rejected")
            self.assertEqual(refused["cards"], report["cards"])
            member = {**answer, "actor_kind": "member"}
            stale = {**member, "answer": {**member["answer"], "digest": "0" * 64}}
            refused = invoke(workspace, {"action": "answer", "answer": stale})
            self.assertEqual(refused["error_code"], "answer_rejected")
            invoke(workspace, {"action": "answer", "answer": member})
            recovered = invoke(workspace, {"action": "query", "answer": member})
            self.assertEqual(recovered["answered_card_id"], card["id"])
            self.assertEqual(recovered["stages"][6], {"code": "C1", "state": "completed"})
            self.assertNotEqual(recovered["state"], "candidate_ready")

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
            report = invoke(workspace, {"action": "submit"})
            card = report["cards"][0]
            words = card["expect"]["properties"]["actions"]["items"]["properties"]["word"]["enum"]
            answer = {
                "card_id": card["id"], "revision": card["revision"], "input_digest": INPUT_DIGEST,
                "answer": {"actions": [{"word": word, "act": "keep", "reason": "S3: Procedure term."}
                                       for word in words]},
                "reason": "Confirmed against the fixed procedure.", "evidence": [SOURCE_REF],
                "actor_id": WORKSPACE_ID, "created_at": "2026-12-02T00:00:00Z",
            }
            # Discard the accepted response, as if the host timed out before reading it.
            invoke(workspace, {"action": "answer", "answer": answer})
            recovered = invoke(workspace, {"action": "query", "answer": answer})
            self.assertEqual(recovered["answered_card_id"], card["id"])
            self.assertEqual(recovered["state"], "waiting_for_answer")
            self.assertEqual(len(recovered["cards"]), 1)
            self.assertNotEqual(recovered["cards"][0]["id"], card["id"])
            self.assertIn("fixes", recovered["cards"][0]["expect"]["properties"])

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

    def test_bound_embedding_receipt_runs_real_b5_b6_and_recovers_without_resubmission(self):
        with tempfile.TemporaryDirectory() as workspace:
            config = {"model": "test-semantic", "revision": "2026-12-01", "gateway_id": "b" * 64}
            report = prepare_vectors(workspace, config)
            self.assertEqual(report["state"], "queued")
            job = report["embedding_request"]
            self.assertGreater(len(job["terms"]), 0)
            self.assertEqual({key: job[key] for key in config}, config)
            recovered = invoke(workspace, {"action": "query", "embedding_config": config})
            self.assertEqual(recovered["embedding_request"], job)
            receipt = {key: value for key, value in job.items() if key not in {"terms", "cancel"}}
            receipt.update(state="succeeded", data=[
                {"index": index, "embedding": [1.0, 0.8 + index * 0.001, 0.2]}
                for index in range(len(job["terms"]))])
            complete = invoke(workspace, {"action": "query", "embedding_config": config, "embedding_result": receipt})
            self.assertEqual(complete["state"], "answered")
            self.assertEqual(complete["error_code"], "")
            self.assertEqual([s["state"] for s in complete["stages"][:6]], ["completed"] * 6)
            self.assertEqual([s["state"] for s in complete["stages"][6:]], ["pending"] * 11)
            self.assertNotIn("embedding_request", complete)
            self.assertEqual(complete["artifacts"], [])
            resumed = invoke(workspace, {"action": "query"})
            self.assertEqual(resumed["stages"], complete["stages"])
            self.assertEqual(resumed["embedding"], complete["embedding"])
            self.assertNotIn("embedding_request", resumed)

    def test_embedding_rejects_changed_identity_and_invalid_vectors_without_losing_the_job(self):
        with tempfile.TemporaryDirectory() as workspace:
            config = {"model": "test-semantic", "revision": "r1", "gateway_id": "b" * 64}
            report = prepare_vectors(workspace, config)
            job = report["embedding_request"]
            changed = invoke(workspace, {"action": "query", "embedding_config": {**config, "revision": "r2"}})
            self.assertEqual(changed["error_code"], "embedding_configuration_changed")
            self.assertEqual(changed["embedding"]["id"], job["id"])
            receipt = {key: value for key, value in job.items() if key not in {"terms", "cancel"}}
            receipt.update(state="succeeded", data=[
                {"index": i, "embedding": [1.0, 0.8]} for i in range(len(job["terms"]))])
            for broken in ({**receipt, "revision": "r2"}, {**receipt, "data": []},
                           {**receipt, "data": [{"index": i, "embedding": [0.0, 0.0]}
                                                for i in range(len(job["terms"]))]},
                           {**receipt, "data": [{"index": i, "embedding": [float("nan"), 0.8]}
                                                for i in range(len(job["terms"]))]}):
                rejected = invoke(workspace, {"action": "query", "embedding_config": config, "embedding_result": broken})
                self.assertEqual(rejected["error_code"], "embedding_result_invalid")
                self.assertEqual(rejected["embedding"]["id"], job["id"])
                self.assertNotEqual(rejected["stages"][4]["state"], "completed")
            recovered = invoke(workspace, {"action": "query", "embedding_config": config})
            self.assertEqual(recovered["embedding_request"]["id"], job["id"])
            self.assertEqual(recovered["embedding_request"]["terms"], job["terms"])

    def test_embedding_cancel_waits_for_terminal_receipt_and_cannot_be_resurrected(self):
        with tempfile.TemporaryDirectory() as workspace:
            config = {"model": "test-semantic", "revision": "r1", "gateway_id": "b" * 64}
            report = prepare_vectors(workspace, config)
            job = report["embedding_request"]
            for action in ("cancel", "query", "build"):
                waiting = invoke(workspace, {"action": action, "embedding_config": config})
                self.assertEqual(waiting["state"], "running")
                self.assertTrue(waiting["embedding_request"]["cancel"])
                self.assertEqual(waiting["embedding_request"]["id"], job["id"])
            receipt = {key: value for key, value in job.items() if key not in {"terms", "cancel"}}
            receipt["state"] = "cancelled"
            stopped = invoke(workspace, {"action": "query", "embedding_config": config, "embedding_result": receipt})
            self.assertEqual(stopped["state"], "cancelled")
            self.assertNotIn("embedding_request", stopped)
            replay = invoke(workspace, {"action": "submit", "embedding_config": config})
            self.assertEqual(replay["state"], "cancelled")
            self.assertNotEqual(replay["stages"][4]["state"], "completed")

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
