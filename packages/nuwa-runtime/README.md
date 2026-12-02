# Managed Nuwa runtime

This opt-in, host-local component provides a fixed synthetic probe and a durable
text-snapshot extraction process using the pinned Nuwa preparation and construction
builders. It is not the standalone plugin. The normal CLI release/build does not
install or distribute it.

## Build and verify

From the repository root, with `uv` installed:

```sh
make nuwa-runtime
make test-nuwa-runtime
```

The builder verifies `source.lock.json` and the deterministic source archive,
creates a fresh Python 3.12.13 environment, and installs hash-locked
dependencies. `jieba` is built from its pinned source archive using the hashed
setuptools backend in `build-requirements.lock`; all other runtime dependencies
require wheels. It never copies an upstream virtual environment or runs the
upstream installer. `requirements.in`/`requirements.lock` deliberately cover
text preparation, native matrix/clustering, task ledger and C1–C11 construction:
jieba, NumPy, PyYAML and jsonschema plus their transitive dependencies. The
upstream full requirements remain in the archive; PDF/OCR dependencies are not
installed or validated.
`dist/local/manifest.json` records installed versions and distribution hashes.
Rebuild on the target host; the generated virtual environment is not portable.
The current Go launcher supports POSIX hosts; only Linux x64 has been verified.

The extraction adapter runs the pinned engine's real B1 intake, B2 routing,
B3 tokenization and B4 machine filtering and semantic review. B4 exposes the
engine's semantic cards followed by its unified check; unanswered cards keep B4
blocked. Structured host answers update proposal fields without adding human
signatures. Only after both reviews settle does B4 report complete. With an
operator-configured durable embedding gateway, the adapter supplies validated
vectors to the native B5 matrix/diagnostic and B6 clustering implementations.
Without that gateway a nonempty noun pool blocks at `embedding_not_configured`.
C1–C11 run one step at a time after an explicit build request. Native semantic
questions and content-bound member review cards block progress until answered.
The report includes the engine version, metamodel, actual stage states and
remaining capability gaps.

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
receipt within the task session. This synthetic probe's session is temporary;
the separate durable API below retains extraction identity, preparation and construction.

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

## Durable extraction process

`multica_ontology_extraction` creates one database-backed extraction identity
for a workspace, task, immutable material revisions, engine, metamodel and
build. The scheduler submits or queries that same identity; client retries use
their original client token, and resume reconciles the saved engine workspace
before it can queue more work. Answers persist with the card revision, input
digest, reason and exact material evidence. A timeout leaves the operation
unknown until a query resolves it. Cancellation reports `cancel_requested`
until the worker confirms it stopped.

The worker receives only currently authorized material snapshots and writes
them to a private per-workspace/per-extraction directory below the absolute
`MULTICA_ONTOLOGY_STATE_DIR`, or `MULTICA_WORKSPACES_ROOT/ontology-extractions`
when the explicit state directory is unset. The server requires a persistent
state root and `MULTICA_NUWA_DIR`; it disables the extraction engine when either
is missing rather than falling back to temporary storage. The root and its
workspace/extraction directories must be private (0700) and cannot be symlinks.
It does not receive model credentials or arbitrary commands. The process
timeout is 20 seconds and reports expose no stderr or exception text. Immutable
inputs, engine state and card decisions survive server restarts. Card prompts
include the registered material type, code nature and original source/version.
Retrieving them sends source text to the configured host model. Extracted terms
may enter the operator-configured embedding gateway below. A build request cannot
bypass unresolved review cards or the native human signing gates.

### Durable candidate construction

After B6, `answered` means preparation is ready for an explicit `build`; no C step
has been completed yet. The same extraction/build identity then drives the native
C1 names, C2 objects, C3 attributes/lifecycle, C4 relations, C5 behaviors, C6 rules,
C7 events, C8 scenes, C9 flows, C10 I/O/cases, and C11 English naming/transcription.
Each query or answer continues the current step. No parallel model loop or
implementation builder is invoked.

Cards have `kind=semantic` or `kind=human_review`. B4 keeps its existing answer
schema. Construction semantic answers wrap the native JSON in `{"result": ...}`;
the expected native format is included in the schema description. Every C step
also requires a member to review the exact native candidates and explicitly
resolve each outstanding manual card, including a reason for anything considered
inapplicable. `expect.default` supplies editable ledger rows, a content digest,
`approve`, and resolution fields. Empty resolution reasons, malformed fields,
unknown segment/cluster anchors and stale digests are rejected before journaling.
Only allowlisted domain fields can be changed; signing fields come from the
trusted authenticated member identity. Task credentials cannot confirm or reject
a human review, and `actor_kind` cannot be supplied in the HTTP answer body.
Membership and current source access are rechecked before dispatching a queued
member answer.

The worker fsyncs an accepted decision before native ledger writes, and flushes
native ledgers before persisting the completed step. Query replays that exact
decision after interrupted writes. Repeated accepted or rejected decisions retain
their original identity. A rejected step stays blocked; cancel it and start from
corrected material when a new extraction is needed. Native transcription errors
also keep the run blocked; they do not authorize skipping a step. If a queued
reviewer's access is revoked, an authorized member can still cancel the run.

C11 requires objects, closed native task cards, valid references and no native
transcription rejects. Only then are nine UTF-8 candidate files flushed and saved
with SHA-256 receipts. Reconciliation verifies their bytes again; changed or
missing artifacts block the run without returning them. Candidates remain
unpublished: the manifest sets `human_approval`, `production_enabled`, and
`multica_extraction.g0_approved` to false. Step confirmations are not G0 approval
and do not authorize publication, binding or business execution.

Human review schemas are limited to 64 KiB, all cards to 2 MiB, each answer to
128 KiB, and total artifacts to 4 MiB. A card exceeding the managed limits blocks
explicitly; split the input or review the resource limit before trying a new run.
PDF/binary import and OCR are not supported by this text-snapshot API; installing
an OCR library alone does not enable either capability. On 2026-12-02 the user
deferred both from the initial scope; follow-up work is tracked in
[ticket 26](../../.scratch/business-ontology-training-squad/issues/26-deferred-pdf-ocr-intake.md)
and does not block candidate review using registered text snapshots. For now,
operators must convert such materials outside the platform, check the resulting
text, and register its provenance. The platform fixes the submitted text; it does
not verify the original document, page/layout mapping, or OCR quality.

### Durable embedding gateway

Configure these **server-owned** variables together (never task custom env or
MCP arguments):

- `MULTICA_ONTOLOGY_EMBEDDING_URL`: gateway base URL, HTTPS or loopback HTTP.
- `MULTICA_ONTOLOGY_EMBEDDING_MODEL`: registered semantic embedding model.
- `MULTICA_ONTOLOGY_EMBEDDING_REVISION`: immutable provider model revision.
- `MULTICA_ONTOLOGY_EMBEDDING_API_KEY`: optional bearer credential.

The gateway is an operator-provided durable job service; a normal synchronous
`/embeddings` endpoint does not satisfy this contract. Invalid partial
configuration fails server startup when the extraction runtime is enabled.
URLs cannot contain credentials, queries or fragments. Redirects and environment
proxies are disabled; each HTTP operation has an eight-second deadline.
Credentials and the endpoint stay in Go. Python receives only the model,
revision, endpoint identity hash and validated receipts. Public reports expose
job metadata, never terms, vectors, credentials or upstream error bodies.

The worker persists and fsyncs its job identity and exact ordered term digest
before network submission. Identity binds workspace, extraction, build, source
snapshot digest, terms, gateway hash, model and revision. The gateway implements:

- `GET /jobs/{id}`: return the existing receipt. Only an authoritative 404 permits
  an idempotent `PUT` with the same identity; transport errors never create a
  different job.
- `PUT /jobs/{id}`: accept JSON containing `id`, `model`, `revision`, `gateway_id`,
  `input_digest`, `state` and ordered `terms`. Repeating the same input returns
  the same job; conflicting input must be rejected.
- `DELETE /jobs/{id}`: receive job identity metadata without terms. Persist a
  cancellation tombstone even if no PUT arrived, and never execute a later PUT
  for that identity. Return the receipt, keeping `queued`/`running` until remote
  execution really stops. A 404 is not cancellation confirmation.

Job identities and tombstones must survive gateway restarts and remain retained
for the extraction lifetime; an expired idempotency cache is insufficient. All
successful responses contain `id`, `model`, `revision`, `gateway_id`,
`input_digest`, and `state` (`queued`, `running`, `succeeded`, `failed`, or
`cancelled`). A successful embedding receipt additionally contains
`data: [{"index": 0, "embedding": [0.1, 0.2]}]` with one indexed row per term.
The input digest is SHA-256 of compact UTF-8 JSON of the ordered terms (unescaped
Unicode/HTML, except JSON-escaped U+2028/U+2029). Index permutation, shape, finite values, nonzero vectors and
identity are validated in Go and Python. The managed slice caps terms at 512,
dimensions at 4096, and total vector scalars at 131072; larger inputs require
splitting the source or a reviewed resource-limit change.

Queued/running jobs reconcile through the existing scheduler. Uncertainty
retains the original identity for Resume; a configuration change requires
restoring the original gateway/model/revision. Cancel remains requested until
a terminal receipt confirms the remote work stopped. A completed receipt is
cached privately and reused after restart. Only external transport is replaced:
native B5 similarity diagnostics, degeneracy guards, B6 clustering, material
regime detection and semantic fingerprints remain active. No dev/fake vectors
or automatic human signatures are introduced. Preparation completion reports
`answered` and keeps C1–C11 pending until a build is requested.

Design ontology stays in the read-only vendor tree. Candidate business files
from the synthetic probe are written only in its per-task directory; durable
candidates stay in their private extraction directory. The probe
marks ledger rows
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
