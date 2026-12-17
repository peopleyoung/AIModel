#!/usr/bin/env bash
set -euo pipefail

# Verify that user-facing UI locales, web shell, runtime labels, tool outputs,
# prompts, and email templates do not leak upstream "Multica" or "DeepSeek Harness"
# branding. Internal package names (@multica/*, github.com/multica-ai/*) and the
# internal runtime protocol handshake (deepseek-harness-sdk-runtime) are excluded.

python3 - <<'PY'
import glob, json, re, sys

errors = []

# 1. All locale JSON values
pat_locale = re.compile(r"(multica|deepseek\s*harness|deepseek-harness)", re.I)
def walk_locale(obj, path, kp=""):
    if isinstance(obj, dict):
        for k, v in obj.items():
            walk_locale(v, path, f"{kp}.{k}" if kp else k)
    elif isinstance(obj, list):
        for i, v in enumerate(obj):
            walk_locale(v, path, f"{kp}[{i}]")
    elif isinstance(obj, str):
        if pat_locale.search(obj):
            errors.append(f"[locale] {path}:{kp}: {obj}")

for f in sorted(glob.glob("packages/views/locales/**/*.json", recursive=True)):
    walk_locale(json.load(open(f, encoding="utf-8")), f)

# 2. Web shell & frontend display files
frontend_files = [
    "apps/web/app/layout.tsx",
    "apps/web/app/manifest.ts",
    "apps/web/app/(landing)/page.tsx",
    "apps/web/app/(auth)/login/page.tsx",
    "apps/web/platform/document-title.ts",
    "apps/web/public/favicon.svg",
    "packages/core/runtimes/display.ts",
    "packages/views/onboarding/templates/install-runtime-issue.ts",
    "packages/views/runtimes/components/provider-logo.tsx",
]
pat_fe = re.compile(r"(Multica Native|DeepSeek Harness|multica\.ai|@multica_hq|\"Multica\"|'Multica'|multica-builtin)")
for f in frontend_files:
    for i, line in enumerate(open(f, encoding="utf-8"), 1):
        stripped = line.strip()
        if stripped.startswith("//") or stripped.startswith("*"):
            continue
        if pat_fe.search(line):
            errors.append(f"[frontend] {f}:{i}: {stripped}")

# 3. Backend user-visible prompt / runtime / email / tool output files
backend_files = [
    "server/internal/daemon/harness_prompt.go",
    "server/internal/daemon/execenv/native_context.go",
    "server/internal/daemon/harness_backend.go",
    "server/pkg/agent/harness.go",
    "server/pkg/brand/brand.go",
    "server/internal/service/email.go",
    "server/internal/service/agent_ready.go",
    "server/internal/handler/onboarding_shim.go",
]
pat_be = re.compile(r"(DeepSeek Harness|Multica Native|Multica Helper|multica-builtin|mcp__multica__|DSH_MULTICA_ENV|\"Multica\"|multica\.ai)")
for f in backend_files:
    for i, line in enumerate(open(f, encoding="utf-8"), 1):
        stripped = line.strip()
        if stripped.startswith("//"):
            continue
        if "github.com/multica-ai/" in line:
            continue
        if pat_be.search(line):
            errors.append(f"[backend] {f}:{i}: {stripped}")

if errors:
    print(f"Brand leak check FAILED ({len(errors)} issue(s)):", file=sys.stderr)
    for e in errors:
        print("  " + e, file=sys.stderr)
    sys.exit(1)

print("Brand leak check PASSED: 0 leaks across locales, web shell, frontend display, and backend user-facing files.")
PY
