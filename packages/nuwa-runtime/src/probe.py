"""Adapt the pinned Nuwa task ledger and C11 writer to one synthetic material."""
import hashlib
import json
from pathlib import Path

from jsonschema import Draft202012Validator
import yaml

from schema import ANSWER_SCHEMA
from extract import config, store
from extract.stages import b1_intake
from extract.builders import build_id, build_ledger as ledger, build_transcribe

FILES = ("m1-object-model.yaml", "m2-behavior-model.yaml", "m3-rule-model.yaml", "me-event-model.yaml",
         "m4-scene-model.yaml", "m6-flow-model.yaml", "io-model.yaml", "cases.yaml", "manifest.json")
KINDS = {"objects": "object", "attributes": "attr", "behaviors": "behavior", "rules": "rule", "events": "event",
         "scenes": "scene", "flows": "flow", "io": "io", "cases": "case"}


def sha(data):
    return hashlib.sha256(data).hexdigest()


class ProbeError(Exception):
    pass


class Probe:
    def __init__(self, root, workspace, identity):
        self.root, self.workspace, self.identity = root, workspace, identity
        self.text = (root / "fixture.txt").read_text()
        self.source = sha(self.text.encode())
        self.key = "multica-probe-v1:" + self.source
        self.cfg = config.load_config(str(workspace))

    def report(self):
        manifest = json.loads((self.root / "manifest.json").read_text())
        return {"validation_scope": "synthetic_text_probe", "production_enabled": False, "human_approval": False,
                "provenance": {"nuwa_version": manifest["nuwa_version"], "source_sha256": manifest["source_sha256"],
                               "dependencies_sha256": manifest["dependencies_sha256"], "dependencies": manifest["dependencies"],
                               "input_sha256": self.source, "python_version": manifest["python_version"]},
                "compatibility": {"protocol": 1, "nuwa_declared_harness": manifest["upstream_harness"],
                                  "scope": "task-ledger and C11 text candidate subset; not the standalone plugin"},
                "embedding": {"status": "not_configured", "used": False, "text_egress": "none",
                              "prerequisite": "Configure and review an embedding gateway and source-text egress before general extraction."},
                "semantic_model": {"loop": "host_harness", "real_model_validated": False,
                                   "text_egress": "Synthetic source text enters the configured host model through task cards."},
                "capabilities": {"rule_execution": False, "event_dispatch": False, "flow_scheduling": False,
                                 "code_execution": False, "publication": False},
                "gaps": ["No real model or embedding validation", "No PDF/OCR, word clustering or general extraction validation",
                         "Business commands, rules, events and flows are declarations only", "No human review or publication"]}

    def tasks(self):
        rows = ledger.model_tasks(str(self.workspace))
        return [{"task_id": row["tid"], "prompt": row["prompt"], "expect": ANSWER_SCHEMA} for row in rows]

    def start(self):
        inputs = self.workspace / "input"
        if not inputs.exists():
            inputs.mkdir()
            (inputs / "fixture.txt").write_text(self.text)
            store.ensure_dirs(str(self.workspace))
            materials, segments, _notes = b1_intake.intake(str(self.workspace), str(inputs), "repair-probe")
            store.write_ledger(str(self.workspace), materials)
            store.rewrite_segments(str(self.workspace), segments)
            build_id.resign(str(self.workspace))
        ledger.llm_candidates(self.cfg, "MulticaSyntheticOntology", self.text, workspace=str(self.workspace), key=self.key,
                              expect=json.dumps(ANSWER_SCHEMA, ensure_ascii=False), payload={"source_sha256": self.source})
        return {**self.report(), "status": "waiting_for_answer" if self.tasks() else "answered", "tasks": self.tasks()}

    def answer(self, request):
        answer = request.get("answer")
        if not isinstance(request.get("reason"), str) or not request["reason"].strip() or len(request["reason"]) > 1000:
            raise ProbeError("answer_reason_required")
        if next(Draft202012Validator(ANSWER_SCHEMA).iter_errors(answer), None):
            raise ProbeError("invalid_structured_answer")
        self.validate_answer(answer)
        rows = [r for r in ledger.model_tasks(str(self.workspace), status="") if r["tid"] == request.get("card_id")]
        if len(rows) != 1 or rows[0].get("answer_key") != self.key:
            raise ProbeError("unknown_or_stale_card")
        if rows[0].get("status") == "已处理" and rows[0].get("answer") != answer:
            raise ProbeError("answer_conflict")
        ledger.settle_model_task(str(self.workspace), request["card_id"], answer, source="synthetic_host", reason=request["reason"])
        return {**self.report(), "status": "answered"}

    @staticmethod
    def validate_answer(answer):
        names = {group: {r["name"] for r in rows} for group, rows in answer.items()}
        for group, rows in answer.items():
            if len(names[group]) != len(rows) or len({r["en_name"] for r in rows}) != len(rows):
                raise ProbeError("duplicate_answer_name")
        def require(value, group):
            if value not in names[group]:
                raise ProbeError("invalid_answer_reference")
        for group in ("attributes", "behaviors", "rules"):
            for row in answer[group]:
                require(row["object"], "objects")
        for row in answer["behaviors"]:
            fields = {r["name"] for r in answer["attributes"] if r["object"] == row["object"]}
            if any(post["field"] not in fields for post in row["post"]):
                raise ProbeError("invalid_answer_reference")
        for row in answer["rules"]:
            for behavior in row["used_by"]:
                require(behavior, "behaviors")
        for row in answer["events"]:
            require(row["producer"], "behaviors")
        for row in answer["scenes"]:
            require(row["entry"], "behaviors")
            for step in row["steps"]:
                require(step["ref"], {"action": "behaviors", "check": "rules", "fact": "events"}[step["type"]])
        for row in answer["flows"]:
            for obj in row["objects"]:
                require(obj, "objects")
            activities = {a["name"] for a in row["activities"]}
            for activity in row["activities"]:
                if activity["type"] == "场景调用":
                    require(activity.get("use_case"), "scenes")
                if activity.get("next") and activity["next"] not in activities:
                    raise ProbeError("invalid_answer_reference")

    def build(self):
        receipt = self.workspace / "receipt.json"
        if receipt.exists():
            return json.loads(receipt.read_text())
        answer = ledger.llm_candidates(self.cfg, "MulticaSyntheticOntology", self.text, workspace=str(self.workspace), key=self.key)
        if answer is None:
            return {**self.report(), "status": "waiting_for_answer", "tasks": self.tasks()}
        # Use the original C11 writer; never invoke agent_forge or generated implementations.
        for group, kind in KINDS.items():
            rows = []
            for item in answer[group]:
                row = {k: v for k, v in item.items() if k != "en_name"}
                row["source"] = "fixture.txt#" + self.source
                rows.append(ledger.new_row(status="confirmed", signed_by="synthetic_host", **row))
            ledger.write(str(self.workspace), {
                "object": ledger.OBJECTS, "attr": ledger.ATTRS, "behavior": ledger.BEHAVIORS,
                "rule": ledger.RULES, "event": ledger.EVENTS, "scene": ledger.SCENES,
                "flow": ledger.FLOWS, "io": ledger.IO, "case": ledger.CASES,
            }[kind], rows)
        names = []
        for group, kind in KINDS.items():
            for row in answer[group]:
                names.append(ledger.new_row(status="confirmed", signed_by="synthetic_host", kind={"attr": "attribute", "io": "table"}.get(kind, kind),
                                            cn_name=row["name"], en_name=row["en_name"], source="synthetic-probe"))
        ledger.write(str(self.workspace), ledger.EN, names)
        report, rejects, _notes = build_transcribe.transcribe(str(self.workspace), self.cfg, "repair-probe", strict_tasks=True, project="repair-probe")
        if rejects or report.get("ref_check", {}).get("errors"):
            raise ProbeError("candidate_rejected")
        output = Path(report["out_dir"]).resolve()
        if not output.is_relative_to(self.workspace):
            raise ProbeError("invalid_output_location")
        self.validate(output)
        manifest = json.loads((output / "manifest.json").read_text())
        manifest["human_approval"] = False
        manifest["production_enabled"] = False
        manifest["multica_probe"] = {"synthetic": True, "human_approval": False, "production_enabled": False,
                                    "source_sha256": self.source, "implementation_execution": False}
        (output / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n")
        artifacts = []
        for name in FILES:
            if name.endswith(".yaml"):
                path = output / name
                # Replace upstream's generic approval boilerplate on our copy only.
                path.write_text(path.read_text().replace("机器转录 + 三闸签字（decisions.json）",
                                "Synthetic host-confirmed candidate; no human approval or production authority"))
            data = (output / name).read_bytes()
            artifacts.append({"name": name, "sha256": sha(data), "bytes": len(data), "content": data.decode()})
        result = {**self.report(), "status": "candidate_ready", "artifacts": artifacts,
                "evidence": {"build_id": store.read_state(str(self.workspace))["run"]["build_id"],
                             "answered_cards": 1, "engine_ref_check": report.get("ref_check", {}),
                             "open_engine_tasks": len(ledger.open_tasks(str(self.workspace)))}}
        if result["evidence"]["open_engine_tasks"]:
            raise ProbeError("candidate_has_open_tasks")
        receipt.write_text(json.dumps(result, ensure_ascii=False))
        return result

    @staticmethod
    def validate(output):
        # Independently inspect files and cross-references, rather than trusting the engine's self-check.
        docs = {name: yaml.safe_load((output / name).read_text()) for name in FILES if name.endswith(".yaml")}
        objects = {r["name"] for r in docs[FILES[0]].get("aggregates", [])}
        behaviors = {r["name"] for r in docs[FILES[1]].get("behaviors", [])}
        rules = {r["name"] for r in docs[FILES[2]].get("rules", [])}
        events = {r["name"] for r in docs[FILES[3]].get("events", [])}
        scenes = {r["name"] for r in docs[FILES[4]].get("use_cases", [])}
        flows = docs[FILES[5]].get("flows", [])
        if not all((objects, behaviors, rules, events, scenes, flows, docs["io-model.yaml"].get("tables"), docs["cases.yaml"].get("cases"))):
            raise ProbeError("incomplete_candidate")
        for row in docs[FILES[1]]["behaviors"] + docs[FILES[2]]["rules"]:
            if row.get("object") not in objects:
                raise ProbeError("invalid_object_reference")
        for row in docs[FILES[3]]["events"]:
            if row.get("producer") not in behaviors:
                raise ProbeError("invalid_event_reference")
        for row in docs[FILES[4]]["use_cases"]:
            for step in row.get("steps", []):
                if step.get("ref") not in {"action": behaviors, "check": rules, "fact": events}.get(step.get("type"), set()):
                    raise ProbeError("invalid_scene_reference")
        for row in flows:
            for activity in row.get("activities", []):
                if activity.get("type") == "场景调用" and activity.get("use_case") not in scenes:
                    raise ProbeError("invalid_flow_reference")
