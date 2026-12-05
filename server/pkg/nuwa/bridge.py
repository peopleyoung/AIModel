"""Translate Multica extraction actions to the pinned Nuwa engine."""
import contextlib
import hashlib
import json
import os
import re
import runpy
import sys
from pathlib import Path


FILES = (
    "manifest.json", "m1-object-model.yaml", "m2-behavior-model.yaml",
    "m3-rule-model.yaml", "me-event-model.yaml", "m4-scene-model.yaml",
    "m6-flow-model.yaml", "io-model.yaml", "cases.yaml",
)


def execute(runtime, workspace, request):
    sys.path.insert(0, str(runtime))
    tools = runpy.run_path(str(runtime / "mcp" / "mcp_server.py"))
    from extract import config, store
    from extract.builders import build_flow, build_ledger, build_pipeline
    from engine.agent_forge import emit, loader, rules

    action = request["action"]
    domain = request["domain"]
    args = request.get("arguments") or {}
    if action == "prepare":
        from extract.builders import build_id
        from extract.stages import b5_encode, b6_cluster
        state = store.read_state(workspace)
        if state.get("run", {}).get("progress_step") == "b5":
            cfg = config.load_config(workspace)
            segments = store.read_segments(workspace)
            words, _, provider = b5_encode.encode(workspace, cfg)
            clusters = b6_cluster.cluster(workspace, segments, cfg)
            channels = {}
            for segment in segments:
                name = segment["route"]["channel"]
                channels[name] = channels.get(name, 0) + 1
            regime, evidence = tools["orchestrator"]._decide_regime(segments, channels)
            state = store.read_state(workspace)
            state["run"].update(stage="clustered", material_regime=regime,
                                material_regime_source="auto", material_regime_evidence=evidence)
            store.write_state(workspace, state)
            fingerprint = build_id.resign(workspace)
            return {"ok": True, "stage": "materials_review",
                    "summary": {"words": len(words), "clusters": len(clusters),
                                "provider": provider, "build_id": fingerprint}}
        summary = json.loads(tools["run_pipeline"](
            workspace, str(Path(workspace) / "input"), domain, assemble=False, confirm=True,
        ))
        if not summary["ok"]:
            return summary
        build_id.resign(workspace)
        return {"ok": True, "summary": summary, "stage": "materials_review"}
    if action == "evidence":
        segment_id = args["segment_id"]
        segment = store.get_segment(workspace, segment_id)
        if segment is None:
            return {"ok": False, "error": "Unknown evidence segment"}
        material_id = segment_id.split("#", 1)[0]
        ledger = next((row for row in store.read_ledger(workspace) if row["mat_id"] == material_id), None)
        return {"ok": True, "text": segment.get("text", ""), "input_name": ledger["fname"] if ledger else ""}
    if action == "status":
        state = store.read_state(workspace).get("run", {})
        return {"ok": True, "progress": state, "pending": pending_questions(tools, workspace)}
    if action == "tasks":
        result = json.loads(tools["query_model_tasks"](workspace, limit=5))
        pending = {card["tid"]: card for card in build_ledger.model_tasks(workspace, status="待处理")}
        for card in result.get("asks_human", []):
            card["expect"] = pending[card["task_id"]].get("expect", "")
        if result.get("tasks") or result.get("asks_human"):
            result["next"] = (
                "Call answer once per model card with arguments.task_id, arguments.result as JSON matching expect, "
                "and arguments.reason. Use the latest extraction.revision after each response. "
                'If the evidence is insufficient, use result={"__ask_human__":"reason"} to ask the user. '
                "Ask the user to handle any asks_human cards in the chat extraction panel. "
                "After the model cards are answered, call build again for the current phase."
            )
        result["pending"] = pending_questions(tools, workspace)
        if args.get("include_manual") is True:
            result["manual_cards"] = manual_task_details(workspace, build_ledger)
        return result
    if action in ("answer", "human_answer"):
        task_id = args["task_id"]
        pending = build_ledger.model_tasks(workspace, status="待处理")
        card = next((card for card in pending if card["tid"] == task_id), None)
        if card is None:
            return {"ok": False, "error": "Task card is no longer pending"}
        if bool(card.get("ask_human")) != (action == "human_answer"):
            return {"ok": False, "error": "Task card requires a different responder"}
        result = json.loads(tools["backfill_model_result"](
            workspace, task_id=task_id, result=json.dumps(args["result"], ensure_ascii=False),
            reason=args["reason"], confirm=True,
        ))
        if action == "answer" and result.get("ok") and card.get("prompt"):
            record_reusable_answer(workspace, store, card, args["result"])
        if result.get("ok"):
            if result.get("escalated"):
                next_step = "Ask the user to answer this card in the chat extraction panel."
            elif result["open_left_model"]:
                next_step = "Call tasks for the remaining model cards and use the updated extraction.revision for the next answer."
            else:
                next_step = "Call build with the current phase to apply these answers. Handle pending human decisions in the chat extraction panel."
            suffix = "\n下一步："
            result["report"] = result["report"].removesuffix(suffix + result["next"]) + suffix + next_step
            result["next"] = next_step
        return result
    if action == "build":
        build_flow.require_material_confirmed(workspace)
        summary = build_pipeline.build_ontology(
            workspace, config.load_config(workspace), domain, phase=args["phase"], data_access="api",
        )
        reused = reuse_model_cards(workspace, request.get("prior"), tools, store, build_ledger)
        result = {"ok": True, "summary": summary, "pending": pending_questions(tools, workspace)}
        if reused:
            result["reused_model_cards"] = reused
            result["next"] = "Run the same build phase again to apply the reused answers."
        return result
    if action == "confirm_materials":
        receipt = build_flow.need_receipt(workspace, "give")
        code = receipt_code(workspace, receipt)
        return build_flow.confirm_materials(workspace, code, gap_classes=args.get("gaps", []))
    if action == "confirm_words":
        return json.loads(tools["sign_word_actions"](
            workspace, words=args["words"], approve=args["approve"], confirm=True,
        ))
    if action == "confirm_elements":
        count, details = build_pipeline.sign_elements(
            workspace, args["kind"], args["names"], approve=args["approve"], signed_by="human",
        )
        return {"ok": True, "changed": count, "details": details}
    if action == "correct_element":
        return json.loads(tools["backfill_element"](
            workspace, kind=args["kind"], name=args["name"],
            fields=json.dumps(args["fields"], ensure_ascii=False), confirm=True, create=args.get("create") is True,
        ))
    if action == "transcribe":
        report = json.loads(tools["transcribe_ontology"](
            workspace, domain, data_access="api", confirm=True,
        ))
        if not report["ok"]:
            return report
        if report.get("rejects") or report.get("incomplete"):
            return {"ok": False, "error": "Resolve transcription rejections", "report": report}
        if any(card.get("ask_human") for card in build_ledger.model_tasks(workspace, status="待处理")):
            return {"ok": False, "error": "Resolve the pending human decisions", "report": report}
        index = loader.ModelIndex(str(Path(workspace) / "ontology"))
        spec = rules.compile_spec(index)
        if spec.get("errors"):
            return invalid_candidate(spec, report)
        return candidate(workspace, report)
    if action == "publish":
        result = candidate(workspace, {})
        if result["files"] != request["files"]:
            return {"ok": False, "error": "Candidate has changed"}
        output = Path(workspace) / "catalog"
        index = loader.ModelIndex(str(Path(workspace) / "ontology"))
        spec = rules.compile_spec(index)
        if spec.get("errors"):
            return invalid_candidate(spec, {})
        emit.emit_catalog(str(output), index, spec)
        receipt = build_flow.need_receipt(workspace, "semantic")
        alignment = build_flow.sign_alignment(workspace, receipt_code(workspace, receipt))
        if not alignment["ok"]:
            return alignment
        receipt = build_flow.need_receipt(workspace, "body")
        approval = build_flow.sign_body(workspace, True, code=receipt_code(workspace, receipt))
        if not approval["ok"]:
            return approval
        result["catalog"] = json.loads((output / "mcp" / "gen" / "catalog.json").read_text())
        result["catalog"]["behaviors"] = [
            {"name": item["name"], "label": item.get("cn_name") or item["name"],
             "description": str(item.get("note") or "")}
            for item in index.behaviors()
        ]
        return result
    raise ValueError("Unknown extraction action")


def pending_questions(tools, workspace):
    summary = tools["_pending_summary"](workspace)
    summary.pop("batch_accept_hint", None)
    return summary


def manual_task_details(workspace, ledger):
    cards = [card for card in ledger.open_tasks(workspace) if not card.get("prompt")]
    parents = {}
    if any(card["kind"] == "c2_parent" for card in cards):
        parents = {row["name"]: row.get("parent") for row in ledger.read(workspace, ledger.OBJECTS)}

    details = []
    for card in cards:
        context = card.get("context") or {}
        options = context.get("options") or context.get("candidates") or []
        item = {
            "card_id": card["tid"],
            "kind": card["kind"],
            "target": card["target"],
            "question": context.get("question") or card.get("need") or card["kind"],
            "reason": card.get("reason") or "",
            "source": card.get("source") or "",
            "options": [option for option in options if isinstance(option, str)] if isinstance(options, list) else [],
        }
        recommended = context.get("recommended_default") or context.get("recommended") or context.get("recommend")
        if isinstance(recommended, str) and recommended:
            item["recommended_default"] = recommended
        if card["kind"] == "c2_parent" and parents.get(card["target"]):
            item["proposed_parent"] = parents[card["target"]]
        details.append(item)
    return details


def receipt_code(workspace, receipt):
    text = (Path(workspace) / receipt["file"]).read_text(encoding="utf-8")
    return text.splitlines()[0].rsplit("：", 1)[1]


def reuse_model_cards(workspace, prior, tools, store, ledger):
    if not prior or not Path(prior).is_dir():
        return []
    history = {item["digest"]: item for item in store.read_jsonl(prior, "multica-model-answers.jsonl")}
    if not history:
        return []
    current = {seg["seg_id"]: seg["text"] for seg in store.read_segments(workspace)}
    reused = []
    for card in ledger.model_tasks(workspace, status="待处理"):
        if card.get("ask_human"):
            continue
        fingerprint = model_card_fingerprint(card, current)
        old = history.get(fingerprint)
        if not old:
            continue
        outcome = json.loads(tools["backfill_model_result"](
            workspace, task_id=card["tid"], result=json.dumps(old["answer"], ensure_ascii=False),
            reason="Reused from the prior material snapshot after checking matching task text and cited segments.",
            confirm=True,
        ))
        if outcome.get("ok"):
            reused.append(card["tid"])
            store.append_jsonl(workspace, "multica-model-answers.jsonl", old)
    return reused


def model_card_fingerprint(card, segments):
    refs = sorted(set(re.findall(r"MAT-[\w-]+#P\d+", card["prompt"])))
    if not refs or any(ref not in segments for ref in refs):
        return None
    payload = [card.get("kind"), card.get("expect"), card["prompt"], [segments[ref] for ref in refs]]
    return hashlib.sha256(json.dumps(payload, ensure_ascii=False).encode()).hexdigest()


def record_reusable_answer(workspace, store, card, answer):
    if isinstance(answer, dict) and "__ask_human__" in answer:
        return
    segments = {seg["seg_id"]: seg["text"] for seg in store.read_segments(workspace)}
    digest = model_card_fingerprint(card, segments)
    if digest:
        store.append_jsonl(workspace, "multica-model-answers.jsonl", {"digest": digest, "answer": answer})


def candidate(workspace, report):
    output = Path(workspace) / "ontology"
    return {
        "ok": True,
        "report": report,
        "files": {name: (output / name).read_text(encoding="utf-8") for name in FILES},
    }


def invalid_candidate(spec, report):
    return {"ok": False, "error": "Resolve ontology validation errors",
            "validation_errors": spec["errors"], "report": report}


def main():
    runtime = Path(sys.argv[1])
    workspace = sys.argv[2]
    request = json.load(sys.stdin)
    with contextlib.redirect_stdout(sys.stderr):
        try:
            # Strip external proxy inheritance. Only the Go-owned embedding
            # endpoint is supplied to the engine process.
            os.environ["NO_PROXY"] = "127.0.0.1"
            result = execute(runtime, workspace, request)
        except Exception as error:
            result = {"ok": False, "error": str(error)}
    json.dump(result, sys.stdout, ensure_ascii=False, allow_nan=False)


if __name__ == "__main__":
    main()
