"""One bounded request per process. Semantic inference belongs to the host."""
import json
import contextlib
import io
import os
from pathlib import Path
import re
import sys
import uuid

ROOT = Path(__file__).resolve().parent
WORK = Path(sys.argv[1]).resolve(strict=True)
sys.path[:0] = [str(ROOT), str(ROOT / "vendor/engine")]


def audit(event, args):
    if event.startswith(("socket.", "subprocess.", "os.exec", "os.spawn")) or event in {"os.system", "os.posix_spawn"}:
        raise PermissionError("probe_external_execution_denied")
    if event == "open" and not isinstance(args[0], int):
        path = Path(args[0]).resolve()
        writing = args[2] & (os.O_WRONLY | os.O_RDWR | os.O_CREAT | os.O_TRUNC | os.O_APPEND)
        if writing and not path.is_relative_to(WORK):
            raise PermissionError("probe_write_outside_workspace")
        if not writing and path != Path("/dev/urandom") and not any(path.is_relative_to(base) for base in (WORK, ROOT, Path(sys.base_prefix))):
            raise PermissionError("probe_read_outside_managed_input")
    if event in {"os.mkdir", "os.remove", "os.rmdir", "os.rename"}:
        for raw in args[:2] if event == "os.rename" else args[:1]:
            if not Path(raw).resolve().is_relative_to(WORK):
                raise PermissionError("probe_write_outside_workspace")


def main():
    raw = sys.stdin.buffer.read((256 << 10) + 1)
    if len(raw) > 256 << 10:
        return {"status": "failed", "error": "request_too_large", "production_enabled": False}
    request = json.loads(raw)
    allowed = {"action", "synthetic", "workspace_id", "task_id", "card_id", "answer", "reason"}
    if not isinstance(request, dict) or set(request) - allowed:
        raise ValueError("invalid_request")
    uuid.UUID(request["workspace_id"])
    if not isinstance(request["task_id"], str) or not re.fullmatch(r"[A-Za-z0-9_-]{1,100}", request["task_id"]):
        raise ValueError("invalid_identity")
    if request.get("action") not in {"start", "tasks", "answer", "build", "report"}:
        raise ValueError("unsupported_action")
    if "synthetic" in request and type(request["synthetic"]) is not bool:
        raise ValueError("invalid_synthetic_mode")
    binding = {"workspace_id": request["workspace_id"], "task_id": request["task_id"]}
    binding_path = WORK / "binding.json"
    if binding_path.exists():
        if json.loads(binding_path.read_text()) != binding:
            return {"status": "failed", "error": "scope_mismatch", "production_enabled": False}
    from probe import Probe
    probe = Probe(ROOT, WORK, binding)
    if request["action"] == "report":
        receipt = WORK / "receipt.json"
        return json.loads(receipt.read_text()) if receipt.exists() else {**probe.report(), "status": "available"}
    if request["action"] == "start" and not request.get("synthetic"):
        return {**probe.report(), "status": "blocked", "error": "embedding_not_configured",
                "next": "This probe requires explicit synthetic=true. Real embedding needs a separately reviewed gateway and source-text egress approval."}
    if not binding_path.exists():
        if request["action"] == "start":
            binding_path.write_text(json.dumps(binding))
        else:
            return {**probe.report(), "status": "blocked", "error": "probe_not_started"}
    if request["action"] == "start":
        return probe.start()
    if request["action"] == "tasks":
        return {**probe.report(), "status": "waiting_for_answer" if probe.tasks() else "answered", "tasks": probe.tasks()}
    if request["action"] == "answer":
        return probe.answer(request)
    if request["action"] == "build":
        return probe.build()
    raise ValueError("unsupported_action")


if __name__ == "__main__":
    os.environ.clear()
    os.environ.update({"HOME": str(WORK), "TMPDIR": str(WORK), "LANG": "C.UTF-8"})
    sys.addaudithook(audit)
    try:
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            result = main()
    except Exception as error:
        # Import failures and malformed requests must retain the one-object protocol.
        probe_error = getattr(sys.modules.get("probe"), "ProbeError", ())
        result = {"status": "failed", "error": str(error) if isinstance(error, probe_error) else "probe_failed",
                  "failure_type": type(error).__name__, "production_enabled": False}
    print(json.dumps(result, ensure_ascii=False))
