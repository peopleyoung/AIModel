"""Durable, bounded adapter for the pinned Nuwa preparation and construction stages."""
import contextlib
import fcntl
import hashlib
import json
import math
import os
from pathlib import Path
import re
import sys
import time
import uuid

ROOT = Path(__file__).resolve().parent
WORK = Path(sys.argv[1]).resolve(strict=True)
sys.path[:0] = [str(ROOT), str(ROOT / "vendor/engine")]

MAX_REQUEST = 8 << 20
MAX_SOURCE_BYTES = 4 << 20
ENGINE_VERSION = "0.9.8.4"
METAMODEL = "nuwa-six-model-v1"
ADAPTER_FILE = WORK / "extraction.json"
LOCK_FILE = WORK / "extraction.lock"
MAX_TERMS = 512
MAX_VECTOR_DIM = 4096
MAX_VECTOR_SCALARS = 131072


class ExtractionError(Exception):
    def __init__(self, code):
        super().__init__(code)
        self.code = code


def _audit(event, args):
    if (event.startswith(("socket.", "subprocess.", "os.exec", "os.spawn"))
            or event in {"os.system", "os.posix_spawn"}):
        raise PermissionError("managed_external_access_denied")
    if event == "open" and not isinstance(args[0], int):
        path = Path(args[0]).resolve()
        writing = args[2] & (os.O_WRONLY | os.O_RDWR | os.O_CREAT | os.O_TRUNC | os.O_APPEND)
        if writing and not path.is_relative_to(WORK):
            raise PermissionError("managed_write_outside_workspace")
        if not writing and path != Path("/dev/urandom") and not any(
                path.is_relative_to(base) for base in (WORK, ROOT, Path(sys.base_prefix))):
            raise PermissionError("managed_read_outside_inputs")
    if event in {"os.mkdir", "os.remove", "os.rmdir", "os.chmod", "os.chown"}:
        if not Path(args[0]).resolve().is_relative_to(WORK):
            raise PermissionError("managed_write_outside_workspace")
    if event in {"os.rename", "os.replace"}:
        if any(not Path(raw).resolve().is_relative_to(WORK) for raw in args[:2]):
            raise PermissionError("managed_write_outside_workspace")


def _read_request():
    raw = sys.stdin.buffer.read(MAX_REQUEST + 1)
    if len(raw) > MAX_REQUEST:
        raise ExtractionError("request_too_large")
    try:
        request = json.loads(raw)
    except (UnicodeDecodeError, json.JSONDecodeError):
        raise ExtractionError("invalid_request")
    allowed = {"action", "id", "workspace_id", "build_id", "operation_id",
               "input_digest", "sources", "answer", "embedding_config", "embedding_result"}
    if not isinstance(request, dict) or set(request) - allowed:
        raise ExtractionError("invalid_request")
    if request.get("action") not in {"submit", "query", "answer", "build", "cancel"}:
        raise ExtractionError("unsupported_action")
    for key in ("id", "workspace_id", "build_id", "operation_id"):
        try:
            request[key] = str(uuid.UUID(request[key]))
        except (ValueError, TypeError, KeyError, AttributeError):
            raise ExtractionError("invalid_identity")
    if not isinstance(request.get("input_digest"), str) or not re.fullmatch(
            r"[0-9a-f]{64}", request["input_digest"]):
        raise ExtractionError("invalid_input_digest")
    request["sources"] = _validate_sources(request.get("sources"), request["input_digest"])
    return request


def _validate_sources(raw_sources, input_digest):
    if not isinstance(raw_sources, list) or not 1 <= len(raw_sources) <= 16:
        raise ExtractionError("invalid_sources")
    sources = []
    total = 0
    for source in raw_sources:
        if not isinstance(source, dict) or set(source) != {
                "id", "name", "content", "sha256", "material_type", "code_nature",
                "original_source", "source_version"} or any(not isinstance(value, str) for value in source.values()):
            raise ExtractionError("invalid_source")
        source_id, name, content, digest = (source["id"], source["name"], source["content"], source["sha256"])
        match = re.fullmatch(r"([0-9a-fA-F-]{36})@([1-9][0-9]*)#([0-9a-f]{64})", source_id or "")
        if not match or not isinstance(name, str) or not isinstance(content, str) or not isinstance(digest, str):
            raise ExtractionError("invalid_source")
        if match.group(3) != digest or "\x00" in content:
            raise ExtractionError("invalid_source")
        encoded = content.encode("utf-8")
        total += len(encoded)
        if total > MAX_SOURCE_BYTES or hashlib.sha256(encoded).hexdigest() != digest:
            raise ExtractionError("invalid_source_digest")
        sources.append({**source, "id": source_id.lower()})

    refs = []
    for source in sources:
        match = re.fullmatch(r"([0-9a-f-]{36})@([1-9][0-9]*)#([0-9a-f]{64})", source["id"])
        refs.append({"material_id": str(uuid.UUID(match.group(1))),
                     "revision": int(match.group(2)), "sha256": match.group(3)})
    refs.sort(key=lambda item: item["material_id"])
    expected = hashlib.sha256(json.dumps(
        refs, ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()
    if expected != input_digest:
        raise ExtractionError("input_digest_mismatch")
    return sources


def _atomic_json(path, value):
    temporary = path.with_name(path.name + ".tmp")
    with open(temporary, "w", encoding="utf-8") as stream:
        json.dump(value, stream, ensure_ascii=False, separators=(",", ":"))
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(temporary, path)
    directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)


def _load_state():
    if not ADAPTER_FILE.exists():
        return None
    try:
        with open(ADAPTER_FILE, encoding="utf-8") as stream:
            return json.load(stream)
    except (OSError, json.JSONDecodeError):
        raise ExtractionError("saved_extraction_state_invalid")


def _save_state(state):
    _atomic_json(ADAPTER_FILE, state)


def _new_state(request):
    return {
        "protocol": 1,
        "id": request["id"],
        "workspace_id": request["workspace_id"],
        "build_id": request["build_id"],
        "input_digest": request["input_digest"],
        "source_refs": [{key: value for key, value in item.items() if key != "content"}
                        for item in request["sources"]],
        "card_fingerprints": {},
        "status": "queued",
        "error_code": "",
    }


def _bind_state(request, state):
    if state is None:
        state = _new_state(request)
        _save_state(state)
        return state
    if any(state.get(key) != request[key] for key in
           ("id", "workspace_id", "build_id", "input_digest")):
        raise ExtractionError("extraction_identity_conflict")
    expected = [{key: value for key, value in item.items() if key != "content"} for item in request["sources"]]
    actual = state.get("source_refs", [])
    if actual != expected:
        raise ExtractionError("extraction_input_conflict")
    return state


def _write_sources(request, state):
    input_dir = WORK / "input"
    input_dir.mkdir(mode=0o700, exist_ok=True)
    files = []
    for index, source in enumerate(request["sources"], 1):
        name = "source-%02d.txt" % index
        path = input_dir / name
        raw = source["content"].encode("utf-8")
        if path.exists():
            if hashlib.sha256(path.read_bytes()).hexdigest() != source["sha256"]:
                raise ExtractionError("saved_input_changed")
        else:
            with open(path, "xb") as stream:
                stream.write(raw)
                stream.flush()
                os.fsync(stream.fileno())
        files.append({"name": name, "sha256": source["sha256"]})
    saved = state.get("input_files")
    if saved is not None and saved != files:
        raise ExtractionError("extraction_input_conflict")
    state["input_files"] = files
    _save_state(state)
    return input_dir


def _engine_modules():
    from extract import config, store
    from extract.builders import build_id, build_ledger
    from extract.stages import b1_intake, b2_route, b3_words, b4_filter
    return config, store, build_id, build_ledger, b1_intake, b2_route, b3_words, b4_filter


def _stamp(store, stage, step, extra=None):
    state = store.read_state(str(WORK))
    run = state.setdefault("run", {})
    run["stage"] = stage
    run.setdefault("steps", {})[step] = {
        "status": "done", "at": time.strftime("%Y-%m-%dT%H:%M:%S")}
    if extra:
        run["steps"][step].update(extra)
    store.write_state(str(WORK), state)


def _engine_prepared(store):
    run = (store.read_state(str(WORK)).get("run") or {})
    steps = run.get("steps") or {}
    return all((steps.get(step) or {}).get("status") == "done"
               for step in ("b1", "b2", "b3", "b4", "b4semantic", "b4unified"))


def _run_preparation(request, state):
    config, store, build_id, _ledger, b1_intake, b2_route, b3_words, b4_filter = _engine_modules()
    input_dir = _write_sources(request, state)
    store.ensure_dirs(str(WORK))
    cfg = config.load_config(str(WORK))
    domain = "MC" + request["id"].replace("-", "")[:10]
    current_stage = "B1"
    try:
        steps = (store.read_state(str(WORK)).get("run") or {}).get("steps") or {}
        if (steps.get("b1") or {}).get("status") != "done":
            materials, segments, _notes = b1_intake.intake(
                str(WORK), str(input_dir), domain,
                origin_map={item["name"]: "文档存档" for item in state["input_files"]})
            store.write_ledger(str(WORK), materials)
            store.rewrite_segments(str(WORK), segments)
            _stamp(store, "intake", "b1",
                   extra={"materials": len(materials), "segments": len(segments)})
        else:
            materials = store.read_ledger(str(WORK))
            segments = store.read_segments(str(WORK))

        current_stage = "B2"
        if (steps.get("b2") or {}).get("status") != "done":
            segments, materials, _notes = b2_route.route_all(str(WORK), materials, segments, cfg)
            store.rewrite_segments(str(WORK), segments)
            store.write_ledger(str(WORK), materials)
            _stamp(store, "routed", "b2",
                   extra={"channels": sorted({s["route"]["channel"] for s in segments})})

        current_stage = "B3"
        if (steps.get("b3") or {}).get("status") != "done":
            _words, segments = b3_words.extract(str(WORK), segments, cfg)
            store.rewrite_segments(str(WORK), segments)
            _stamp(store, "routed", "b3", extra={"words": len(_words)})

        current_stage = "B4"
        if (steps.get("b4") or {}).get("status") != "done":
            valid = b4_filter.filter_words(str(WORK), cfg)
            _stamp(store, "routed", "b4", extra={"words": len(valid)})
        else:
            valid = store.read_jsonl(str(WORK), "valid_words.jsonl")
        # Replay accepted proposals without manufacturing the engine's human sign.
        # This also recovers a crash between settling a card and saving its words.
        by_word = {row["word"]: row for row in valid}
        for task in _ledger.read(str(WORK), _ledger.TASKS):
            if task.get("status") != "已处理":
                continue
            kind = task.get("kind")
            if kind not in (b4_filter.SEMANTIC_KIND, b4_filter.UNIFIED_KIND):
                continue
            unified = kind == b4_filter.UNIFIED_KIND
            for row in (task.get("answer") or {}).get("fixes" if unified else "actions", []):
                target = by_word.get(row.get("word"))
                if target is not None:
                    prefix = "llm_unified_" if unified else "llm_"
                    target[prefix + "act"] = row["act"]
                    target[prefix + "reason"] = row["reason"]
                    target[prefix + ("to" if unified else "merge_to")] = row.get("to", "")
        store.write_jsonl(str(WORK), "valid_words.jsonl", valid)
        batches, _ = b4_filter.dispatch_semantic_filter(str(WORK), valid, cfg)
        if not batches:
            _stamp(store, "routed", "b4semantic")
            batches, _ = b4_filter.dispatch_semantic_unified_check(str(WORK), valid, cfg)
            if not batches:
                _stamp(store, "routed", "b4unified")
        build_id.resign(str(WORK))
    except ExtractionError:
        raise
    except ModuleNotFoundError as error:
        state["failed_stage"] = current_stage
        state["error_code"] = (
            "tokenizer_dependency_missing" if current_stage == "B3" and error.name == "jieba"
            else "engine_stage_failed")
        state["status"] = "blocked"
        _save_state(state)
        return
    except Exception:
        state["failed_stage"] = current_stage
        state["error_code"] = "engine_stage_failed"
        state["status"] = "blocked"
        _save_state(state)
        return

    state["failed_stage"] = ""
    state["error_code"] = "embedding_not_configured" if _engine_prepared(store) else ""
    state["status"] = "waiting_for_answer"
    _save_state(state)


def _engine_progress(store):
    try:
        return store.read_state(str(WORK))
    except (OSError, ValueError, TypeError):
        return {}


def _embedding_identity(raw):
    if (not isinstance(raw, dict) or set(raw) != {"model", "revision", "gateway_id"}
            or any(not isinstance(value, str) or not value.strip() or len(value) > 200
                   or any(ord(char) < 32 for char in value) for value in raw.values())
            or not re.fullmatch(r"[0-9a-f]{64}", raw["gateway_id"])):
        raise ExtractionError("embedding_configuration_invalid")
    return raw


def _embedding_receipt(job, receipt):
    keys = ("id", "model", "revision", "gateway_id", "input_digest")
    if (not isinstance(receipt, dict) or any(receipt.get(key) != job[key] for key in keys)
            or receipt.get("state") not in {"queued", "running", "succeeded", "failed", "cancelled"}
            or set(receipt) - {*keys, "state", "data"}):
        raise ExtractionError("embedding_result_invalid")
    if receipt["state"] != "succeeded":
        if receipt.get("data"):
            raise ExtractionError("embedding_result_invalid")
        return None
    rows = receipt.get("data")
    if not isinstance(rows, list) or len(rows) != len(job["terms"]):
        raise ExtractionError("embedding_result_invalid")
    vectors = [None] * len(rows)
    dimension = None
    for row in rows:
        if (not isinstance(row, dict) or set(row) != {"index", "embedding"}
                or type(row["index"]) is not int or not 0 <= row["index"] < len(rows)
                or vectors[row["index"]] is not None):
            raise ExtractionError("embedding_result_invalid")
        vector = row["embedding"]
        if (not isinstance(vector, list) or not 1 <= len(vector) <= MAX_VECTOR_DIM
                or len(vector) * len(rows) > MAX_VECTOR_SCALARS
                or (dimension is not None and dimension != len(vector))
                or any(type(x) not in (int, float) or not math.isfinite(x)
                       or abs(x) > 1e10 for x in vector)
                or sum(x * x for x in vector) <= 1e-24):
            raise ExtractionError("embedding_result_invalid")
        dimension = len(vector)
        vectors[row["index"]] = vector
    return vectors


def _run_vectors(request, state, store):
    from extract import config, embedding
    from extract.builders import build_id
    from extract.stages import b4_filter, b5_encode, b6_cluster

    steps = (store.read_state(str(WORK)).get("run") or {}).get("steps") or {}
    if (steps.get("b6") or {}).get("status") == "done":
        build_id.resign(str(WORK))
        state.update(status="answered", failed_stage="", error_code="")
        _save_state(state)
        return
    records = store.read_jsonl(str(WORK), "valid_words.jsonl")
    words = [row["word"] for row in b4_filter.kept_words(records, pools={"noun"})]
    if len(words) > MAX_TERMS or any(len(word.encode("utf-8")) > 1024 for word in words):
        raise ExtractionError("embedding_term_limit_exceeded")
    job = state.get("embedding")
    supplied_config = request.get("embedding_config")
    if supplied_config is not None:
        supplied_config = _embedding_identity(supplied_config)
    if job is None and words:
        if supplied_config is None:
            state.update(status="blocked", failed_stage="B5", error_code="embedding_not_configured")
            _save_state(state)
            return
        encoded = json.dumps(words, ensure_ascii=False, separators=(",", ":"))
        encoded = encoded.replace("\u2028", "\\u2028").replace("\u2029", "\\u2029")
        digest = hashlib.sha256(encoded.encode()).hexdigest()
        identity = [request[key] for key in ("workspace_id", "id", "build_id", "input_digest")]
        identity += [digest, supplied_config]
        job = {**supplied_config, "input_digest": digest, "terms": words, "state": "queued",
               "id": str(uuid.uuid5(uuid.NAMESPACE_URL, json.dumps(identity, sort_keys=True, ensure_ascii=False)))}
        state["embedding"] = job
        # Persist the external identity before the host may submit anything.
        _save_state(state)
    if job:
        if words != job["terms"]:
            raise ExtractionError("embedding_input_changed")
        if supplied_config is not None and any(job[key] != supplied_config[key] for key in supplied_config):
            raise ExtractionError("embedding_configuration_changed")
        receipt = request.get("embedding_result", state.get("embedding_receipt"))
        if receipt is not None:
            _embedding_receipt(job, receipt)
            job["state"] = receipt["state"]
            state["embedding_receipt"] = receipt
            _save_state(state)
        if job["state"] != "succeeded":
            error = "embedding_" + job["state"] if job["state"] in {"failed", "cancelled"} else ""
            state.update(status="blocked" if error else job["state"], failed_stage="B5" if error else "", error_code=error)
            _save_state(state)
            return
        vectors = _embedding_receipt(job, state["embedding_receipt"])
    else:
        vectors = []
    cfg = config.load_config(str(WORK))
    if job:
        cfg["embedding"].update(provider="embedding_api", model=job["model"], revision=job["revision"])
        # The native semantic fingerprint must cover the actual model revision.
        _atomic_json(WORK / "config.yaml", {"embedding": cfg["embedding"]})
    current_stage = "B5"
    try:
        if (steps.get("b5") or {}).get("status") != "done":
            original = embedding.embed_words

            def supplied_vectors(actual_words, _cfg):
                if actual_words != words:
                    raise ExtractionError("embedding_input_changed")
                return vectors, "embedding_api:" + job["model"] + "@" + job["revision"]

            # Replace only the external transport; matrix/diagnostics remain native.
            embedding.embed_words = supplied_vectors
            try:
                _words, _matrix, mark = b5_encode.encode(str(WORK), cfg)
            finally:
                embedding.embed_words = original
            _stamp(store, "routed", "b5", {"words": len(words), "provider": mark})
        diagnostic = b5_encode.load_diag(str(WORK))
        if diagnostic is None or diagnostic.get("degenerate"):
            raise ExtractionError("embedding_matrix_degenerate")
        current_stage = "B6"
        segments = store.read_segments(str(WORK))
        clusters = b6_cluster.cluster(str(WORK), segments, cfg)
        from extract.orchestrator import _decide_regime, _resolve_regime
        counts = {}
        for segment in segments:
            channel = segment["route"]["channel"]
            counts[channel] = counts.get(channel, 0) + 1
        automatic, evidence = _decide_regime(segments, counts)
        regime, source = _resolve_regime("", automatic)
        native_state = store.read_state(str(WORK))
        native_state["run"].update(material_regime=regime, material_regime_source=source,
                                   material_regime_evidence=evidence)
        store.write_state(str(WORK), native_state)
        _stamp(store, "clustered", "b6", {"clusters": len(clusters), "material_regime": regime})
        build_id.resign(str(WORK))
    except Exception as error:
        state.update(status="blocked", failed_stage=current_stage,
                     error_code=error.code if isinstance(error, ExtractionError) else "engine_stage_failed")
        _save_state(state)
        return
    state.update(status="answered", failed_stage="", error_code="")
    _save_state(state)


def _cancel_vectors(request, state):
    job = state.get("embedding")
    if job and request.get("embedding_result") is not None:
        _embedding_receipt(job, request["embedding_result"])
        job["state"] = request["embedding_result"]["state"]
        state["embedding_receipt"] = request["embedding_result"]
    stopped = not job or job["state"] in {"succeeded", "failed", "cancelled"}
    state.update(status="cancelled" if stopped else "running", cancel_requested=True, error_code="")
    _save_state(state)


def _source_evidence(request, store):
    try:
        materials = store.read_ledger(str(WORK))
    except Exception:
        materials = []
    by_hash = {}
    for material in materials:
        by_hash.setdefault(material.get("sha256") or "", []).append(material.get("mat_id") or "")
    lines = ["\n\n来源快照引用（提交答案时，evidence 必须使用方括号中的完整引用）："]
    for source in request["sources"]:
        ids = by_hash.get(source["sha256"], [])
        engine_id = ", ".join(ids) if ids else "尚未登记"
        label = " ".join(source["name"].split())[:120]
        lines.append("- Nuwa 材料 %s；来源 %s；名称 %s" % (engine_id, source["id"], label))
        metadata = {key: source[key] for key in ("material_type", "code_nature", "original_source", "source_version")}
        lines.append("  来源元数据（historical 仅供历史参考，不代表现行业务）：" + json.dumps(metadata, ensure_ascii=False))
    return "\n".join(lines)


def _cards(request, state, ledger, store):
    try:
        tasks = ledger.model_tasks(str(WORK), status="待处理")
    except Exception:
        return []
    import construction
    review = construction.review_card(state)
    if review:
        tasks.append(review)
    evidence = _source_evidence(request, store)
    fingerprints = state.setdefault("card_fingerprints", {})
    result = []
    for task in tasks:
        task_id = str(task.get("tid") or "")
        prompt = str(task.get("prompt") or "") + evidence
        expect = _answer_schema(task)
        fingerprint = hashlib.sha256(json.dumps(
            [prompt, expect], ensure_ascii=False, sort_keys=True,
            separators=(",", ":")).encode()).hexdigest()
        previous = fingerprints.get(task_id) or {}
        revision = int(previous.get("revision") or 0)
        if previous.get("fingerprint") != fingerprint:
            revision += 1
        fingerprints[task_id] = {"fingerprint": fingerprint, "revision": revision}
        result.append({"id": task_id, "kind": "human_review" if task.get("kind") == "human_review" else "semantic", "revision": revision,
                       "input_digest": request["input_digest"],
                       "prompt": prompt, "expect": expect})
    if (len(result) > 100 or any(len(card["prompt"].encode()) > 1 << 20
                              or len(json.dumps(card["expect"], ensure_ascii=False).encode()) > 64 << 10
                              for card in result)
            or len(json.dumps(result, ensure_ascii=False).encode()) > 2 << 20):
        state.update(status="blocked", error_code="construction_card_size_limit_exceeded")
        result = []
    _save_state(state)
    return result


def _answer_schema(task):
    if task.get("kind") == "human_review":
        return task["expect"]
    from extract.stages import b4_filter
    if task.get("kind") not in {b4_filter.SEMANTIC_KIND, b4_filter.UNIFIED_KIND}:
        import construction
        return construction.model_schema(task)
    field = "fixes" if "统一检查" in (task.get("kind") or "") else "actions"
    return {"type": "object", "properties": {field: {
        "type": "array", "items": {"type": "object", "properties": {
            "word": {"type": "string", "enum": (task.get("payload") or {}).get("words", [])},
            "act": {"type": "string", "enum": ["keep", "drop", "merge"]},
            "reason": {"type": "string", "minLength": 1, "maxLength": 1000},
            "to": {"type": "string", "minLength": 1},
        }, "required": ["word", "act", "reason"], "additionalProperties": False},
    }}, "required": [field], "additionalProperties": False}


def _validate_answer(task, answer):
    import jsonschema
    try:
        jsonschema.validate(answer, _answer_schema(task))
    except jsonschema.ValidationError:
        return False
    from extract.stages import b4_filter
    if task.get("kind") not in {b4_filter.SEMANTIC_KIND, b4_filter.UNIFIED_KIND}:
        return True
    if not isinstance(answer, dict):
        return False
    kind = task.get("kind") or ""
    words = (task.get("payload") or {}).get("words")
    if not isinstance(words, list) or any(not isinstance(word, str) for word in words):
        return False
    field = "fixes" if "统一检查" in kind else "actions"
    rows = answer.get(field)
    if set(answer) != {field} or not isinstance(rows, list):
        return False
    if field == "actions" and len(rows) != len(set(words)):
        return False
    seen = set()
    for row in rows:
        if not isinstance(row, dict) or not {"word", "act", "reason"} <= set(row):
            return False
        word, action, reason = row.get("word"), row.get("act"), row.get("reason")
        if word not in words or word in seen or action not in {"keep", "drop", "merge"}:
            return False
        if not isinstance(reason, str) or not reason.strip() or len(reason) > 1000:
            return False
        if action == "merge" and (not isinstance(row.get("to"), str) or not row["to"].strip()):
            return False
        seen.add(word)
    return field == "fixes" or seen == set(words)


def _apply_answer(request, state, ledger, answer_record):
    if not isinstance(answer_record, dict):
        raise ExtractionError("answer_rejected")
    if set(answer_record) != {
            "card_id", "revision", "input_digest", "answer", "reason", "evidence",
            "actor_id", "created_at"} and set(answer_record) != {
            "card_id", "revision", "input_digest", "answer", "reason", "evidence",
            "actor_id", "actor_kind", "created_at"}:
        raise ExtractionError("answer_rejected")
    card_id = answer_record.get("card_id")
    revision = answer_record.get("revision")
    if answer_record.get("input_digest") != request["input_digest"] or not isinstance(card_id, str):
        raise ExtractionError("answer_rejected")
    tasks = ledger.read(str(WORK), ledger.TASKS)
    task = next((row for row in tasks if row.get("tid") == card_id), None)
    import construction
    review = construction.review_card(state)
    if review and review["tid"] == card_id:
        task = review
    old_review = ((state.get("construction") or {}).get("decisions") or {}).get(card_id)
    if task is None and old_review is None:
        raise ExtractionError("answer_rejected")
    submitted = answer_record["answer"]
    reason = answer_record["reason"]
    evidence = answer_record["evidence"]
    allowed_evidence = {item["id"] for item in request["sources"]}
    if (not isinstance(reason, str) or not reason.strip() or len(reason) > 4000
            or not isinstance(evidence, list) or not evidence
            or any(item not in allowed_evidence for item in evidence)):
        raise ExtractionError("answer_rejected")
    if old_review is not None:
        if old_review == answer_record:
            return
        raise ExtractionError("answer_rejected")
    if task.get("kind") == "human_review":
        _config, store, *_ = _engine_modules()
        _cards(request, state, ledger, store)
        saved_revision = (state.get("card_fingerprints") or {}).get(card_id, {}).get("revision")
        if revision != saved_revision:
            raise ExtractionError("answer_rejected")
        try:
            construction.apply_review(WORK, request, state, answer_record, _save_state)
        except construction.ConstructionError as error:
            raise ExtractionError(str(error))
        return
    if task.get("status") != "已处理":
        _config, store, *_ = _engine_modules()
        _cards(request, state, ledger, store)
    saved_revision = (state.get("card_fingerprints") or {}).get(card_id, {}).get("revision")
    if task.get("status") == "已处理":
        native_submitted = submitted.get("result") if "result" in submitted else submitted
        if (task.get("answer") == native_submitted and task.get("settle_reason") == reason
                and saved_revision == revision):
            return
        raise ExtractionError("answer_rejected")
    if revision != saved_revision or not _validate_answer(task, submitted):
        raise ExtractionError("answer_rejected")
    native_submitted = submitted.get("result") if "result" in submitted else submitted
    ledger.settle_model_task(str(WORK), card_id, native_submitted,
                             source="multica_host", reason=reason)
    if state.get("construction"):
        state["construction"]["generated"] = False
        state["construction"]["review"] = None
        _save_state(state)


def _stages(request, state, engine_state):
    run = engine_state.get("run") or {}
    steps = run.get("steps") or {}
    result = []
    for number in range(1, 7):
        code = "B%d" % number
        keys = {1: ("b1",), 2: ("b2",), 3: ("b3",),
                4: ("b4", "b4semantic", "b4unified"), 5: ("b5",), 6: ("b6",)}[number]
        complete = all((steps.get(key) or {}).get("status") == "done" for key in keys)
        stage_state = "completed" if complete else "pending"
        progress = run.get("progress_step") or ""
        progress_tick = float(run.get("progress_tick") or 0)
        progress_fresh = progress_tick > 0 and time.time() - progress_tick < 180
        if not complete and progress == "b%d" % number and progress_fresh:
            stage_state = "running"
        if not complete and number == 4 and state.get("status") == "waiting_for_answer":
            stage_state = "blocked"
        failed = state.get("failed_stage") == code
        if not complete and number == 5 and (state.get("embedding") or {}).get("state") == "running":
            stage_state = "running"
        if failed:
            stage_state = "blocked"
        if number == 5 and state.get("error_code") == "embedding_not_configured":
            stage_state = "blocked"
        result.append({"code": code, "state": stage_state})

    build_steps = set((state.get("construction") or {}).get("completed", []))
    build_tick = float(run.get("build_tick") or 0)
    build_active = bool(run.get("build_active")) and build_tick > 0 and time.time() - build_tick < 180
    next_build_stage = next(("C%d" % number for number in range(1, 12)
                             if "C%d" % number not in build_steps), "")
    for number in range(1, 12):
        code = "C%d" % number
        complete = code in build_steps and (number != 11 or run.get("stage") == "built")
        stage_state = "completed" if complete else "pending"
        if not complete and build_active and code == next_build_stage:
            stage_state = "running"
        if not complete and state.get("failed_stage") == code:
            stage_state = "blocked"
        result.append({"code": code, "state": stage_state})
    return result


def _report(request, state, action, rejected=False, answered_card_id=""):
    _config, store, _build_id, ledger, *_ = _engine_modules()
    engine_state = _engine_progress(store)
    cards = _cards(request, state, ledger, store)
    prepared = _engine_prepared(store)
    if state.get("status") == "cancelled":
        status = "cancelled"
        error_code = ""
        cards = []
    elif not prepared and state.get("failed_stage"):
        status = "blocked"
        error_code = state.get("error_code") or "engine_stage_failed"
    elif cards:
        status = "waiting_for_answer"
        error_code = state.get("error_code") or ""
    elif prepared:
        status = state.get("status") or "blocked"
        error_code = state.get("error_code") or ""
    else:
        status = "unknown"
        error_code = "external_state_unknown"
    if rejected:
        status = "waiting_for_answer"
        error_code = "answer_rejected"
    import construction
    report = {
        "id": request["id"],
        "build_id": request["build_id"],
        "operation_id": request["operation_id"],
        "input_digest": request["input_digest"],
        "state": status,
        "engine_version": ENGINE_VERSION,
        "metamodel": METAMODEL,
        "error_code": error_code,
        "stages": _stages(request, state, engine_state),
        "cards": cards,
        "artifacts": construction.artifacts(WORK, state.get("construction") or {}) if status == "candidate_ready" else [],
        "gaps": [error_code] if error_code else [],
    }
    job = state.get("embedding")
    if job:
        report["embedding"] = {key: value for key, value in job.items() if key != "terms"}
        if job["state"] not in {"succeeded", "failed", "cancelled"} and status != "cancelled":
            report["embedding_request"] = {**job, "cancel": bool(state.get("cancel_requested"))}
    if answered_card_id:
        report["answered_card_id"] = answered_card_id
    return report


def _execute(request):
    saved_state = _load_state()
    if request["action"] == "query" and saved_state is None:
        raise ExtractionError("external_state_unknown")
    state = _bind_state(request, saved_state)
    if state.get("status") == "cancelled":
        return _report(request, state, "cancel")
    _write_sources(request, state)
    if request["action"] == "cancel" or state.get("cancel_requested"):
        _cancel_vectors(request, state)
        return _report(request, state, "cancel")

    rejected = False
    answered_card_id = ""
    if request["action"] == "answer" or request.get("answer") is not None:
        _config, store, _build_id, ledger, *_ = _engine_modules()
        try:
            _apply_answer(request, state, ledger, request.get("answer"))
        except ExtractionError as error:
            if error.code != "answer_rejected":
                raise
            rejected = True
        if not rejected:
            answered_card_id = request["answer"]["card_id"]
            state["error_code"] = ""
            _save_state(state)

    if request["action"] in {"submit", "query", "answer", "build"}:
        _config, store, _build_id, _ledger, *_ = _engine_modules()
        if not _engine_prepared(store) and not rejected:
            _run_preparation(request, state)

    if _engine_prepared(store) and not rejected:
        try:
            _run_vectors(request, state, store)
        except ExtractionError as error:
            state.update(status="blocked", failed_stage="B5", error_code=error.code)
            _save_state(state)
    if not rejected and request["action"] == "build":
        state["build_requested"] = True
        _save_state(state)
    steps = (_engine_progress(store).get("run") or {}).get("steps") or {}
    if (not rejected and state.get("build_requested")
            and (steps.get("b6") or {}).get("status") == "done"):
        import construction
        try:
            construction.run(WORK, request, state, _save_state)
        except Exception as error:
            state.update(status="blocked", error_code=str(error) if isinstance(error, construction.ConstructionError)
                         else "engine_build_failed")
            _save_state(state)
    return _report(request, state, request["action"], rejected=rejected,
                   answered_card_id=answered_card_id)


def main():
    global _CURRENT_REQUEST
    request = _read_request()
    _CURRENT_REQUEST = request
    with open(LOCK_FILE, "a+b") as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        result = _execute(request)
    return result


if __name__ == "__main__":
    os.environ.clear()
    os.environ.update({"HOME": str(WORK), "TMPDIR": str(WORK), "LANG": "C.UTF-8"})
    sys.addaudithook(_audit)
    try:
        with contextlib.redirect_stdout(sys.stderr):
            output = main()
    except ExtractionError as error:
        output = {"id": _CURRENT_REQUEST.get("id", "") if "_CURRENT_REQUEST" in globals() else "",
                  "build_id": _CURRENT_REQUEST.get("build_id", "") if "_CURRENT_REQUEST" in globals() else "",
                  "operation_id": _CURRENT_REQUEST.get("operation_id", "") if "_CURRENT_REQUEST" in globals() else "",
                  "input_digest": _CURRENT_REQUEST.get("input_digest", "") if "_CURRENT_REQUEST" in globals() else "",
                  "state": "unknown", "engine_version": ENGINE_VERSION, "metamodel": METAMODEL,
                  "error_code": error.code, "stages": [], "cards": [], "artifacts": [], "gaps": []}
    except Exception:
        output = {"id": _CURRENT_REQUEST.get("id", "") if "_CURRENT_REQUEST" in globals() else "",
                  "build_id": _CURRENT_REQUEST.get("build_id", "") if "_CURRENT_REQUEST" in globals() else "",
                  "operation_id": _CURRENT_REQUEST.get("operation_id", "") if "_CURRENT_REQUEST" in globals() else "",
                  "input_digest": _CURRENT_REQUEST.get("input_digest", "") if "_CURRENT_REQUEST" in globals() else "",
                  "state": "unknown", "engine_version": ENGINE_VERSION, "metamodel": METAMODEL,
                  "error_code": "external_state_unknown", "stages": [], "cards": [],
                  "artifacts": [], "gaps": ["external_state_unknown"]}
    print(json.dumps(output, ensure_ascii=False, separators=(",", ":")))
