"""Stepwise native C1-C11 construction with content-bound human decisions."""
import hashlib
import json
import os
from pathlib import Path
import re

FILES = ("m1-object-model.yaml", "m2-behavior-model.yaml", "m3-rule-model.yaml",
         "me-event-model.yaml", "m4-scene-model.yaml", "m6-flow-model.yaml",
         "io-model.yaml", "cases.yaml", "manifest.json")
LEDGERS = (("names.jsonl",), ("objects.jsonl",), ("attrs.jsonl", "lifecycle.jsonl"),
           ("relations.jsonl",), ("behaviors.jsonl",), ("rules.jsonl",),
           ("events.jsonl",), ("scenes.jsonl",), ("flows.jsonl",),
           ("io_ledger.jsonl", "cases.jsonl"), ("en_ledger.jsonl",))
FIELDS = {
    "names.jsonl": "name cluster_no freq ddl_table source check",
    "objects.jsonl": "name category parent evidence ddl_table source en_hint",
    "attrs.jsonl": "object name type required unique enum column source ref default en_hint",
    "lifecycle.jsonl": "object states edges branch_edges source",
    "relations.jsonl": "from_ to rel cardinality cascade source fk_col",
    "behaviors.jsonl": "name object type verb verb_source tables params returns post note source writes pre failure en_hint events",
    "rules.jsonl": "name object attribution type expr expr_status message used_by keywords trigger source en_hint",
    "events.jsonl": "name producer after subscribers payload source en_hint",
    "scenes.jsonl": "name entry goal steps verify_by alt source en_hint",
    "flows.jsonl": "name flow_type objects start end activities source en_hint",
    "io_ledger.jsonl": "kind name cn_name columns path method params returns source en_hint carrier behavior object qkind fields source_query operations headers",
    "cases.jsonl": "name given when then source en_hint",
    "en_ledger.jsonl": "kind cn_name en_name source batch",
}


class ConstructionError(Exception):
    pass


def digest(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, sort_keys=True,
                                     separators=(",", ":")).encode()).hexdigest()


def _field_schema(key):
    text = {"type": "string", "maxLength": 16000}
    if key in {"required", "unique"}:
        return {"type": "boolean"}
    if key in {"cluster_no", "freq"}:
        return {"type": "integer", "minimum": 0}
    if key == "check":
        return {"type": "object"}
    if key in {"states", "enum", "tables", "writes", "used_by", "subscribers", "objects", "fields", "events"}:
        return {"type": "array", "maxItems": 256, "items": text}
    if key in {"edges", "branch_edges"}:
        return {"type": "array", "maxItems": 256, "items": {
            "type": "array", "minItems": 2, "maxItems": 2, "items": text}}
    if key in {"steps", "alt", "activities", "columns", "post", "payload", "operations", "headers"}:
        return {"type": "array", "maxItems": 256, "items": {"type": "object"}}
    if key in {"params", "returns", "keywords"}:
        return {"type": "array", "maxItems": 256, "items": {"anyOf": [text, {"type": "object"}]}}
    if key == "default":
        return {"type": ["string", "number", "boolean", "null"]}
    return text


def _sync_tree(root):
    # Native ledger writers are replayed from the journal after process loss.
    # Flush their files before making stage completion durable in our state.
    for path in root.rglob("*"):
        if path.is_file():
            with open(path, "rb") as stream:
                os.fsync(stream.fileno())
    for path in [*sorted((p for p in root.rglob("*") if p.is_dir()), reverse=True), root]:
        directory = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)


def model_schema(task):
    # The native engine also returns arrays; the HTTP answer envelope is an object.
    shape = {"anyOf": [{"type": "object"}, {"type": "array", "maxItems": 256}]}
    return {"type": "object", "properties": {"result": shape}, "required": ["result"],
            "additionalProperties": False,
            "description": "Put the native JSON answer in result. Native format: " + str(task.get("expect") or "see prompt")}


def _rows(work, number):
    from extract.builders import build_ledger as ledger
    return {name: [{key: value for key, value in row.items() if key in FIELDS[name].split()}
                   for row in ledger.read(str(work), name)] for name in LEDGERS[number - 1]}


def _review(work, request, number):
    from extract.builders import build_ledger as ledger
    tasks = [{key: row.get(key) for key in ("tid", "kind", "target", "need", "reason", "source", "context")}
             for row in ledger.open_tasks(str(work)) if not row.get("prompt")]
    content = {"stage": "C%d" % number, "ledgers": _rows(work, number), "unresolved": tasks,
               "build_id": request["build_id"], "input_digest": request["input_digest"]}
    fingerprint = digest(content)
    props = {}
    for name in LEDGERS[number - 1]:
        props[name] = {"type": "array", "maxItems": 256, "items": {
            "type": "object", "properties": {key: _field_schema(key) for key in FIELDS[name].split()},
            "required": list(ledger.LEDGER_REQUIRED_FIELDS[name]), "additionalProperties": False}}
    resolutions = {row["tid"]: {"type": "string", "minLength": 1, "maxLength": 1000} for row in tasks}
    schema = {"type": "object", "properties": {
        "digest": {"const": fingerprint}, "approve": {"type": "boolean"},
        "ledgers": {"type": "object", "properties": props, "required": list(props), "additionalProperties": False},
        "resolutions": {"type": "object", "properties": resolutions, "required": list(resolutions), "additionalProperties": False},
    }, "required": ["digest", "approve", "ledgers", "resolutions"], "additionalProperties": False}
    schema["default"] = {"digest": fingerprint, "approve": True, "ledgers": content["ledgers"],
                         "resolutions": {row["tid"]: "" for row in tasks}}
    if len(json.dumps(schema, ensure_ascii=False).encode()) > 64 << 10:
        raise ConstructionError("construction_card_size_limit_exceeded")
    return {"tid": "review:C%d:%s" % (number, fingerprint), "kind": "human_review",
            "prompt": ("Review the exact native C%d candidates below. Correct incomplete rows before approval. "
                       "For each unresolved item, record how it was resolved or why it does not apply. "
                       "Only an authenticated workspace member may confirm this extraction step. "
                       "This does not publish the ontology, approve G0 or authorize business operations.\n" % number)
                      + json.dumps(content, ensure_ascii=False, indent=2),
            "expect": schema, "content": content}


def review_card(state):
    return (state.get("construction") or {}).get("review")


def _generate(work, number, cfg):
    from extract.builders import build_domain as domain, build_behavior as behavior, build_scene as scene
    from extract.builders import build_annex as annex
    generators = {1: domain.c1_names, 2: domain.c2_classify, 3: domain.c3_attributes,
                  4: domain.c4_relations, 5: behavior.c5_behaviors, 6: behavior.c6_rules,
                  7: behavior.c7_events, 8: scene.c8_scenes, 9: scene.c9_flows,
                  10: annex.c10_annex, 11: annex.en_complete}
    generators[number](str(work), cfg)


def run(work, request, state, save):
    from extract import config
    from extract.builders import build_ledger as ledger
    construction = state.setdefault("construction", {"number": 1, "completed": [], "generated": False})
    if construction.get("receipt"):
        # A saved receipt is authoritative only while all artifact bytes still match.
        artifacts(work, construction)
        state.update(status="candidate_ready", failed_stage="", error_code="")
        save(state)
        return
    if construction.get("rejected"):
        state.update(status="blocked", failed_stage="C%d" % construction["number"],
                     error_code="construction_review_rejected")
        save(state)
        return
    if construction.get("accepted"):
        _commit_approval(work, state, save)
        return
    number = construction["number"]
    state["failed_stage"] = "C%d" % number
    if not construction["generated"]:
        _generate(work, number, config.load_config(str(work)))
        construction["generated"] = True
        save(state)
    if ledger.model_tasks(str(work), status="待处理"):
        state.update(status="waiting_for_answer", error_code="")
        save(state)
        return
    if not construction.get("review"):
        construction["review"] = _review(work, request, number)
    state.update(status="waiting_for_answer", error_code="")
    save(state)


def _validate_ledgers(work, number, rows):
    from extract import store
    from extract.builders import build_ledger as ledger, build_annex as annex
    segments = {row["seg_id"] for row in store.read_segments(str(work))}
    clusters = {str(row["cluster_no"]) for row in store.read_jsonl(str(work), "clusters.jsonl")}
    for name, entries in rows.items():
        seen = set()
        for row in entries:
            if ledger.missing_required(name, row):
                raise ConstructionError("answer_rejected")
            source = row.get("source")
            if not isinstance(source, str) or not source.strip():
                raise ConstructionError("answer_rejected")
            # Sources must retain an actual native segment/cluster anchor.
            segment_refs = set(re.findall(r"MAT-[\w-]+#P[0-9]+", source))
            cluster_refs = set(re.findall(r"簇:C([0-9]+)", source))
            if (not segment_refs and not cluster_refs
                    or segment_refs - segments or cluster_refs - clusters):
                raise ConstructionError("answer_rejected")
            ident = tuple(str(row.get(key, "")) for key in ("kind", "object", "name", "cn_name", "from_", "to", "rel"))
            if ident in seen:
                raise ConstructionError("answer_rejected")
            seen.add(ident)
            if name == "objects.jsonl" and row.get("category") not in ledger.CATEGORIES:
                raise ConstructionError("answer_rejected")
            if name == "en_ledger.jsonl" and not annex._en_legal(row.get("kind"), row.get("en_name") or ""):
                raise ConstructionError("answer_rejected")
    # An empty candidate must never acquire a successful C11 receipt.
    if number == 11 and not ledger.confirmed_rows(str(work), ledger.OBJECTS):
        raise ConstructionError("answer_rejected")


def apply_review(work, request, state, record, save):
    import jsonschema
    construction = state.get("construction") or {}
    card = construction.get("review")
    accepted = construction.get("accepted")
    if accepted and accepted == record:
        _commit_approval(work, state, save)
        return
    if not card or record.get("actor_kind") != "member":
        raise ConstructionError("answer_rejected")
    if record["card_id"] != card["tid"] or digest(card["content"]) != record["answer"].get("digest"):
        raise ConstructionError("answer_rejected")
    try:
        jsonschema.validate(record["answer"], card["expect"])
    except jsonschema.ValidationError:
        raise ConstructionError("answer_rejected")
    if any(not reason.strip() for reason in record["answer"]["resolutions"].values()):
        raise ConstructionError("answer_rejected")
    if not record["answer"]["approve"]:
        construction.setdefault("decisions", {})[record["card_id"]] = record
        construction["rejected"] = True
        construction["review"] = None
        state.update(status="blocked", error_code="construction_review_rejected")
        save(state)
        return
    _validate_ledgers(work, construction["number"], record["answer"]["ledgers"])
    # Journal the exact decision before writing any native ledger. Query replays it.
    construction["accepted"] = record
    save(state)
    _commit_approval(work, state, save)


def _commit_approval(work, state, save):
    from extract import store
    from extract.builders import build_ledger as ledger
    construction = state["construction"]
    number, record = construction["number"], construction["accepted"]
    for name, rows in record["answer"]["ledgers"].items():
        ledger.write(str(work), name, [{**row, "status": "confirmed", "signed_by": record["actor_id"],
                                      "signed_at": record["created_at"], "version": 1} for row in rows])
    tasks = ledger.read(str(work), ledger.TASKS)
    for task in tasks:
        if task["tid"] in record["answer"]["resolutions"]:
            task.update(status="已处理", settle_reason=record["answer"]["resolutions"][task["tid"]],
                        answer_source="multica_member", settled_at=record["created_at"])
    ledger.write(str(work), ledger.TASKS, tasks)
    # The decision identity makes replay after a partial native write idempotent.
    decisions = store.read_jsonl(str(work), "decisions.json")
    if not any(row.get("card_id") == record["card_id"] for row in decisions):
        store.append_jsonl(str(work), "decisions.json", {**record, "gate": "C%d" % number})
    ledger.refresh_decisions_snapshot(str(work))
    _sync_tree(work / ".workbench")
    construction.setdefault("decisions", {})[record["card_id"]] = record
    construction["review"] = None
    if number == 11:
        _assemble(work, state, save)
        return
    construction["completed"].append("C%d" % number)
    construction.update(number=number + 1, generated=False)
    construction.pop("accepted")
    state.update(status="running", failed_stage="", error_code="")
    save(state)


def _assemble(work, state, save):
    from extract import config
    from extract.builders import build_transcribe, build_ledger as ledger
    cfg = config.load_config(str(work))
    domain = "MC" + state["id"].replace("-", "")[:10]
    # No implementation generation or binding is executed by extraction.
    report, rejects, _notes = build_transcribe.transcribe(str(work), cfg, domain, strict_tasks=True,
                                                        project=domain, data_access="api")
    if (rejects or report.get("incomplete") or report.get("ref_check", {}).get("errors")
            or ledger.open_tasks(str(work))):
        raise ConstructionError("candidate_validation_failed")
    output = Path(report["out_dir"]).resolve()
    if not output.is_relative_to(work):
        raise ConstructionError("candidate_validation_failed")
    manifest_path = output / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    manifest.update(human_approval=False, production_enabled=False,
                    multica_extraction={"id": state["id"], "build_id": state["build_id"],
                                        "input_digest": state["input_digest"], "g0_approved": False,
                                        "publication": False, "implementation_execution": False})
    manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n")
    receipt = []
    total = 0
    for name in FILES:
        path = output / name
        data = path.read_bytes()
        total += len(data)
        if total > 4 << 20:
            raise ConstructionError("candidate_size_limit_exceeded")
        receipt.append({"name": name, "sha256": hashlib.sha256(data).hexdigest(),
                        "path": str(path.relative_to(work))})
    _sync_tree(output)
    _sync_tree(work / ".workbench")
    construction = state["construction"]
    construction["receipt"] = receipt
    construction["completed"].append("C11")
    construction.pop("accepted")
    state.update(status="candidate_ready", failed_stage="", error_code="")
    save(state)


def artifacts(work, construction):
    result = []
    for item in construction.get("receipt", []):
        path = (work / item["path"]).resolve()
        if not path.is_relative_to(work):
            raise ConstructionError("candidate_artifact_changed")
        try:
            data = path.read_bytes()
        except OSError:
            raise ConstructionError("candidate_artifact_changed")
        if hashlib.sha256(data).hexdigest() != item["sha256"]:
            raise ConstructionError("candidate_artifact_changed")
        result.append({"name": item["name"], "sha256": item["sha256"], "content": data.decode("utf-8")})
    return result
