"""Candidate construction acceptance through the real isolated process protocol."""
import hashlib
import json
from pathlib import Path
import re
import tempfile
import unittest

from test_extraction_protocol import (DIST, ROOT, MATERIAL_ID, WORKSPACE_ID, invoke)

TEXT = (ROOT / "src/fixture.txt").read_text()
SHA = hashlib.sha256(TEXT.encode()).hexdigest()
REF = f"{MATERIAL_ID}@1#{SHA}"
DIGEST = hashlib.sha256(json.dumps(
    [{"material_id": MATERIAL_ID, "revision": 1, "sha256": SHA}],
    ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()
SOURCE = [{"id": REF, "name": "repair.txt", "content": TEXT, "sha256": SHA,
           "material_type": "procedure", "code_nature": "not_code",
           "original_source": "Synthetic repair procedure", "source_version": "1"}]
FIXTURE = json.loads((ROOT / "test/fixtures/answer.json").read_text())
CONFIG = {"model": "test-semantic", "revision": "r1", "gateway_id": "b" * 64}


def call(work, **request):
    return invoke(work, {"sources": SOURCE, "input_digest": DIGEST, **request})


def record(card, answer, human=False):
    return {"card_id": card["id"], "revision": card["revision"], "input_digest": DIGEST,
            "answer": answer, "reason": "Reviewed the fixed synthetic repair procedure.",
            "evidence": [REF], "actor_id": WORKSPACE_ID, "actor_kind": "member" if human else "task",
            "created_at": "2026-12-02T00:00:00Z"}


def stage_answer(card):
    content = json.JSONDecoder().raw_decode(card["prompt"].split("\n", 1)[1])[0]
    stage = content["stage"]
    source = "材料:MAT-MC0000000000-001#P01"
    groups = {"C1": {"names.jsonl": [{"name": "维修工单", "source": source, "ddl_table": ""}]},
              "C2": {"objects.jsonl": "objects"},
              "C3": {"attrs.jsonl": "attributes", "lifecycle.jsonl": []},
              "C4": {"relations.jsonl": []}, "C5": {"behaviors.jsonl": "behaviors"},
              "C6": {"rules.jsonl": "rules"}, "C7": {"events.jsonl": "events"},
              "C8": {"scenes.jsonl": "scenes"}, "C9": {"flows.jsonl": "flows"},
              "C10": {"io_ledger.jsonl": "io", "cases.jsonl": "cases"}}
    if stage == "C11":
        kinds = {"objects": "object", "attributes": "attribute", "behaviors": "behavior",
                 "rules": "rule", "events": "event", "scenes": "scene", "flows": "flow", "io": "table", "cases": "case"}
        entries = []
        for group, kind in kinds.items():
            for row in FIXTURE[group]:
                en = {"behavior": "AssignOwner", "rule": "RuleOwnerRequired", "flow": "RepairAssignmentFlow"}.get(kind, row["en_name"])
                entries.append({"kind": kind, "cn_name": row["name"], "en_name": en, "source": source})
        ledgers = {"en_ledger.jsonl": entries}
    else:
        ledgers = {}
        for name, group in groups[stage].items():
            rows = FIXTURE[group] if isinstance(group, str) else group
            ledgers[name] = [{**{k: v for k, v in row.items() if k != "en_name"}, "source": source} for row in rows]
    return {"digest": card["expect"]["properties"]["digest"]["const"], "approve": True,
            "ledgers": ledgers, "resolutions": {t["tid"]: "The supplied corrected rows resolve this gap; no additional lifecycle or relationship is declared by the source."
                                               for t in content["unresolved"]}}


def semantic_answer(card):
    kind = card["id"].split("#")[0]
    if kind == "C2定类三问":
        return {"result": {"answers": [{"index": 1, "q1": "是", "q2": "否", "q3": "否", "parent": "无"}]}}
    if kind == "EN英文命名":
        names = []
        for index, _cn, kind in re.findall(r"(?m)^(\d+)\. (.+?)（类型：([^，]+)，", card["prompt"]):
            value = ("name_" + index if kind in ("attribute", "column", "state_value", "table")
                     else "RuleName" + index if kind == "rule"
                     else "Name" + index + "Flow" if kind == "flow" else "Name" + index)
            names.append({"index": int(index), "en": value})
        return {"result": {"names": names}}
    if kind == "C8场景细节":
        return {"result": {"goal": "维修工单具有负责人", "steps": [], "alt": []}}
    return {"result": []}


@unittest.skipUnless((DIST / "manifest.json").is_file(), "build the managed runtime explicitly first")
class ConstructionProtocolTests(unittest.TestCase):
    def test_all_native_stages_build_nine_verified_files_and_recover_exactly(self):
        with tempfile.TemporaryDirectory() as workspace:
            report = call(workspace, action="submit", embedding_config=CONFIG)
            for field in ("actions", "fixes"):
                card = report["cards"][0]
                rows = [] if field == "fixes" else [
                    {"word": word, "act": "keep", "reason": "The source contains this repair term."}
                    for word in card["expect"]["properties"][field]["items"]["properties"]["word"]["enum"]]
                report = call(workspace, action="answer", embedding_config=CONFIG, answer=record(card, {field: rows}))
            job = report["embedding_request"]
            receipt = {k: v for k, v in job.items() if k not in {"terms", "cancel"}}
            receipt.update(state="succeeded", data=[{"index": i, "embedding": [1.0, 0.8 + i * .001, 0.2]}
                                                    for i in range(len(job["terms"]))])
            report = call(workspace, action="query", embedding_config=CONFIG, embedding_result=receipt)
            self.assertEqual(report["state"], "answered", report)
            report = call(workspace, action="build")
            confirmed = []
            for _ in range(48):
                if report["state"] == "candidate_ready":
                    break
                if report["state"] == "running":
                    report = call(workspace, action="query")
                    continue
                self.assertEqual(report["state"], "waiting_for_answer", report)
                card = report["cards"][0]
                human = card["kind"] == "human_review"
                if human:
                    confirmed.append(card["id"].split(":")[1])
                answer = stage_answer(card) if human else semantic_answer(card)
                report = call(workspace, action="answer", answer=record(card, answer, human))
            self.assertEqual(report["state"], "candidate_ready", report)
            self.assertEqual(confirmed, [f"C{i}" for i in range(1, 12)])
            self.assertEqual([s["state"] for s in report["stages"]], ["completed"] * 17)
            files = {item["name"]: item for item in report["artifacts"]}
            self.assertEqual(set(files), {"m1-object-model.yaml", "m2-behavior-model.yaml", "m3-rule-model.yaml",
                                         "me-event-model.yaml", "m4-scene-model.yaml", "m6-flow-model.yaml",
                                         "io-model.yaml", "cases.yaml", "manifest.json"})
            for artifact in files.values():
                self.assertEqual(hashlib.sha256(artifact["content"].encode()).hexdigest(), artifact["sha256"])
            self.assertIn("RepairOrder", files["m1-object-model.yaml"]["content"])
            self.assertIn("AssignOwner", files["m2-behavior-model.yaml"]["content"])
            manifest = json.loads(files["manifest.json"]["content"])
            self.assertFalse(manifest["production_enabled"])
            self.assertFalse(manifest["human_approval"])
            self.assertFalse(manifest["multica_extraction"]["g0_approved"])
            resumed = call(workspace, action="query")
            self.assertEqual(resumed["state"], "candidate_ready")
            self.assertEqual(resumed["artifacts"], report["artifacts"])
            self.assertEqual(resumed["cards"], [])
            state = json.loads((Path(workspace) / "extraction.json").read_text())
            artifact = Path(workspace) / state["construction"]["receipt"][0]["path"]
            artifact.write_text("changed after completion")
            changed = call(workspace, action="query")
            self.assertEqual(changed["state"], "blocked", changed)
            self.assertEqual(changed["error_code"], "candidate_artifact_changed")
            self.assertEqual(changed["artifacts"], [])
