# Managed Nuwa synthetic probe

This opt-in, host-local component adapts the pinned Nuwa task ledger and C11
writer to one fixed synthetic text. It is not the standalone plugin or a general
customer-material extraction service. The normal CLI release/build does not
install or distribute it.

## Build and verify

From the repository root, with `uv` installed:

```sh
make nuwa-runtime
make test-nuwa-runtime
```

The builder verifies `source.lock.json` and the deterministic source archive,
creates a fresh Python 3.12.13 environment, and installs only hashed binary
dependencies. It never copies an upstream virtual environment or runs the
upstream installer. `requirements.in`/`requirements.lock` deliberately cover
only the text intake/task ledger/C11 subset: PyYAML and jsonschema plus their
transitive dependencies. The upstream full requirements remain in the archive;
PDF/OCR, clustering and embedding dependencies are not installed or validated.
`dist/local/manifest.json` records installed versions and distribution hashes.
Rebuild on the target host; the generated virtual environment is not portable.
The current Go launcher supports POSIX hosts; only Linux x64 has been verified.

Python syntax checks require no installed runtime dependencies. Default protocol
tests skip when this component has not been explicitly built. Root frontend
builds never trigger Python downloads or installs. Invoke the explicit Make
target for acceptance; do not rely on a cached Turbo test result.

## Task tool

Set daemon-owned `MULTICA_NUWA_DIR` to the absolute `dist/local` directory, then
start a task with the existing built-in Harness. Agent `custom_env`, tool
arguments, profiles and PATH discovery cannot select this runtime. Ordinary
tasks expose `multica_ontology_probe`; submission-only preannotation does not.

Use `start` with `synthetic=true`, inspect the returned task's prompt and `expect`
schema, send `answer` with `card_id`, a matching structured `answer` and `reason`,
then `build`. `tasks` retrieves pending cards; `report` returns capability
metadata or the completed receipt. Build/report return nine inline artifacts
with names, SHA-256, byte counts and contents. Repeated builds return the same
receipt within the task session. There is no durable run/resume API yet.

The existing official Harness supplies semantic answers through its normal
model loop. The worker has no model/embedding credential, network access or
second chat loop. Without explicit synthetic mode, start is blocked and reports
`embedding_not_configured` with the egress/configuration prerequisite. Synthetic
mode uses no embedding, including fake vectors. Source text does enter the
existing host model conversation when a card is retrieved; embedding egress is
none. Do not infer authorization to send customer text from this synthetic test.

Task/workspace identities are injected by Go. Each session owns a private
temporary directory, a serialized process protocol, 256 KiB request and 2 MiB
output limits, and a 30-second call timeout. Task close cancels the worker and
removes its directory. No arbitrary input path, executable, command, workspace
override or implementation binding is accepted. Python audit restrictions are
defense in depth for the pinned code, not OS-level tenant isolation. The runtime
and daemon configuration must remain under trusted owner control.

Design ontology stays in the read-only vendor tree. Candidate business files
are written only in the per-task directory. The adapter marks ledger rows
`synthetic_host` solely to exercise C11, which requires confirmed rows; this is
never human approval. Every receipt and candidate manifest says production and
human approval are false. Natural-language rules, events and flows have no
execution, dispatch, scheduling or publication authority.

## Official fake-model integration

After explicitly building both managed components, from `server/`:

```sh
MULTICA_TEST_HARNESS_DIR="$(pwd)/../packages/harness-runtime/dist/linux-x64" \
MULTICA_TEST_NUWA_DIR="$(pwd)/../packages/nuwa-runtime/dist/local" \
go test ./internal/daemon -run TestHarnessDistributionNuwa -count=1 -v
```

This runs the official SDK and the real pinned Python engine against a local
fake Responses model. No personal agent CLI or real provider account is used.
It verifies only this task-card/C11 text subset across the existing Harness
0.2.2-alpha.2 transport and Nuwa 0.9.8.4 (which declares Harness 0.2.2-rc.1).
It does not establish general plugin, real-model, embedding or production
compatibility. See the [task acceptance report](../../docs/engineering/nuwa-managed-probe.zh.md).
