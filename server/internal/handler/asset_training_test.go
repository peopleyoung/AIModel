package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// This executor is test-owned and never starts a process or a training job.
type fakeTrainingExecutor struct {
	requests          []trainingexec.Request
	jobs              map[string]bool
	lostEnsure        bool
	pendingCancel     bool
	complete          bool
	evaluation        bool
	outputPath        string
	cancelReports     string
	statusUnavailable bool
	afterCall         func(trainingexec.Request, trainingexec.Response) trainingexec.Response
}

func (e *fakeTrainingExecutor) Descriptor() trainingexec.Descriptor {
	return trainingexec.Descriptor{ID: "test-runner", CodeSHA256: strings.Repeat("a", 64), EnvironmentSHA256: strings.Repeat("b", 64)}
}
func (e *fakeTrainingExecutor) Call(_ context.Context, r trainingexec.Request) (trainingexec.Response, error) {
	e.requests = append(e.requests, r)
	out := trainingexec.Response{Version: 1, JobID: "test-job-" + r.RunID, State: "running"}
	if e.jobs == nil {
		e.jobs = map[string]bool{}
	}
	switch r.Operation {
	case "ensure":
		e.jobs[r.RunID] = true
		if e.lostEnsure {
			e.lostEnsure = false
			return out, context.DeadlineExceeded
		}
	case "status":
		if e.statusUnavailable {
			return out, context.DeadlineExceeded
		}
		if !e.jobs[r.RunID] {
			return trainingexec.Response{Version: 1, State: "not_found"}, nil
		}
		if e.complete {
			out.State = "succeeded"
			name := e.outputPath
			if name == "" {
				name = "weights.bin"
			}
			if name == "weights.bin" {
				if err := os.WriteFile(filepath.Join(r.OutputDirectory, name), []byte("synthetic weights"), 0600); err != nil {
					return out, err
				}
			}
			out.Outputs = []trainingexec.Output{{Path: name, Role: "weights"}}
			if e.evaluation {
				out.Evaluation = &trainingexec.Evaluation{Device: "synthetic CPU", Metrics: map[string]float64{"accuracy": 0.75}}
			}
		}
	case "cancel":
		if e.cancelReports != "" {
			out.State = e.cancelReports
		} else if !e.pendingCancel {
			out.State = "cancelled"
		}
	default:
		return out, trainingexec.ErrProtocol
	}
	if e.afterCall != nil {
		out = e.afterCall(r, out)
	}
	return out, nil
}

type assetTrainingTest struct {
	f        *assetTransferTest
	svc      *service.AssetTrainingService
	executor *fakeTrainingExecutor
	spec     service.TrainingSpec
}

func newAssetTrainingTest(t *testing.T) *assetTrainingTest {
	return newAssetTrainingBytes(t, "synthetic fixed dataset")
}
func newAssetTrainingBytes(t *testing.T, payload string) *assetTrainingTest {
	t.Helper()
	f := newAssetTransferTest(t, payload)
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	var published service.AssetVersionResponse
	testutil.Call(t, testHandler.PublishAssetVersion, f.scope.request("POST", "/publish", f.scope.owner, map[string]any{"revision": 1}, "assetId", f.record.Asset.ID.String(), "versionId", f.record.Version.ID.String())).Want(200).JSON(&published)
	executor := &fakeTrainingExecutor{}
	svc := &service.AssetTrainingService{Queries: f.svc.Queries, TxStarter: f.svc.TxStarter, Transfers: f.svc, Executors: map[string]trainingexec.Executor{executor.Descriptor().ID: executor}, Root: t.TempDir()}
	descriptor := executor.Descriptor()
	spec := service.TrainingSpec{RunnerID: descriptor.ID, Dataset: service.TrainingReference{VersionID: published.ID.String(), ManifestDigest: published.ManifestDigest.String}, CodeSHA256: descriptor.CodeSHA256, EnvironmentSHA256: descriptor.EnvironmentSHA256, Config: json.RawMessage(`{"epochs":2,"seed":7}`), OutputName: "Synthetic candidate", Framework: "test", TaskType: "classification", TimeoutSeconds: 60}
	return &assetTrainingTest{f, svc, executor, spec}
}
func (x *assetTrainingTest) approve(t *testing.T) {
	t.Helper()
	_, err := x.svc.Authorize(context.Background(), parseUUID(x.f.scope.ws), x.f.record.Asset.ID, x.f.record.Version.ID, parseUUID(x.f.scope.owner), x.spec.Dataset.ManifestDigest, "Reviewed synthetic input for training", true)
	if err != nil {
		t.Fatal(err)
	}
}
func (x *assetTrainingTest) submit(t *testing.T) service.TrainingRun {
	t.Helper()
	out, err := x.svc.Submit(context.Background(), parseUUID(x.f.scope.ws), parseUUID(x.f.scope.member), uuid.NewString(), x.spec)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func (x *assetTrainingTest) row(t *testing.T, id string) db.AssetTrainingRun {
	t.Helper()
	out, err := x.svc.Queries.GetAssetTrainingRun(context.Background(), db.GetAssetTrainingRunParams{WorkspaceID: parseUUID(x.f.scope.ws), ID: parseUUID(id)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func (x *assetTrainingTest) step(t *testing.T, id string) db.AssetTrainingRun {
	t.Helper()
	dbfx.Exec(t, "UPDATE asset_training_run SET poll_at=now()-interval '1 second' WHERE id=$1", id)
	if _, err := x.svc.TickRunner(context.Background(), x.executor.Descriptor().ID); err != nil {
		t.Fatal(err)
	}
	return x.row(t, id)
}

func TestAssetTrainingFixedInputsIdempotencyAndJSONBRestart(t *testing.T) {
	x := newAssetTrainingTest(t)
	changes := 0
	x.svc.OnChanged = func(ws, asset string) {
		if ws != x.f.scope.ws || asset != x.f.record.Asset.ID.String() {
			t.Fatalf("invalid asset event scope: %s %s", ws, asset)
		}
		changes++
	}
	ctx := context.Background()
	ws, actor := parseUUID(x.f.scope.ws), parseUUID(x.f.scope.member)
	token := uuid.NewString()
	if _, err := x.svc.Submit(ctx, ws, actor, token, x.spec); err == nil {
		t.Fatal("unapproved data accepted")
	}
	if _, err := x.svc.Authorize(ctx, ws, x.f.record.Asset.ID, x.f.record.Version.ID, actor, x.spec.Dataset.ManifestDigest, "member cannot authorize", true); err == nil {
		t.Fatal("ordinary member authorized training")
	}
	x.approve(t)
	out, err := x.svc.Submit(ctx, ws, actor, token, x.spec)
	if err != nil {
		t.Fatal(err)
	}
	reordered := x.spec
	reordered.Config = json.RawMessage(`{ "seed": 7, "epochs": 2 }`)
	same, err := x.svc.Submit(ctx, ws, actor, token, reordered)
	if err != nil || same.ID != out.ID {
		t.Fatalf("not idempotent: %+v %v", same, err)
	}
	reordered.OutputName = "different"
	if _, err = x.svc.Submit(ctx, ws, actor, token, reordered); !errors.Is(err, service.ErrAssetConflict) {
		t.Fatalf("changed request accepted: %v", err)
	}
	for _, mutate := range []func(*service.TrainingSpec){func(s *service.TrainingSpec) { s.Dataset.ManifestDigest = strings.Repeat("0", 64) }, func(s *service.TrainingSpec) { s.Dataset.VersionID = uuid.NewString() }, func(s *service.TrainingSpec) { s.EnvironmentSHA256 = strings.Repeat("c", 64) }, func(s *service.TrainingSpec) { s.Config = json.RawMessage(`{"api_key":"secret"}`) }} {
		spec := x.spec
		mutate(&spec)
		if _, err := x.svc.Submit(ctx, ws, actor, uuid.NewString(), spec); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	if state := x.step(t, out.ID.String()).State; state != "preparing" {
		t.Fatal(state)
	}
	// A new coordinator reads PostgreSQL's reordered JSONB, not its original encoding.
	restarted := *x.svc
	x.svc = &restarted
	if state := x.step(t, out.ID.String()).State; state != "running" {
		t.Fatalf("JSONB restart: %s", state)
	}
	if len(x.executor.jobs) != 1 {
		t.Fatal("wrong number of jobs")
	}
	if changes != 2 {
		t.Fatalf("missing committed progress events: %d", changes)
	}
	raw, _ := json.Marshal(service.TrainingRunDTO(x.row(t, out.ID.String())))
	for _, forbidden := range []string{"data.json", "synthetic fixed dataset", "epochs", "job_id", "work_directory"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("read DTO leaked %s", forbidden)
		}
	}
}

func TestAssetTrainingLostEnsureAndCandidateEvaluationExactlyOnce(t *testing.T) {
	x := newAssetTrainingTest(t)
	x.approve(t)
	x.spec.Evaluation = &x.spec.Dataset
	x.spec.EvaluationSplit = "held-out"
	x.spec.EvaluationProtocol = "accuracy with fixed seed"
	x.spec.EvaluationCodeSHA256 = strings.Repeat("c", 64)
	x.executor.lostEnsure = true
	x.executor.complete = true
	x.executor.evaluation = true
	run := x.submit(t)
	id := run.ID.String()
	x.step(t, id)
	if row := x.step(t, id); row.State != "preparing" || row.ErrorCode != "executor_unavailable" {
		t.Fatalf("lost ensure: %+v", row)
	}
	restarted := *x.svc
	x.svc = &restarted
	if row := x.step(t, id); row.State != "running" {
		t.Fatal(row.State)
	}
	if row := x.step(t, id); row.State != "collecting" {
		t.Fatal(row.State)
	}
	row := x.step(t, id)
	if row.State != "succeeded" {
		t.Fatalf("collection: %s %s", row.State, row.ErrorCode)
	}
	x.step(t, id)
	if len(x.executor.jobs) != 1 {
		t.Fatal("lost response duplicated job")
	}
	var ensureCount int
	for _, r := range x.executor.requests {
		if r.Operation == "ensure" {
			ensureCount++
		}
	}
	if ensureCount != 2 {
		t.Fatalf("ensure count %d", ensureCount)
	}
	v, err := x.svc.Queries.GetAssetVersion(context.Background(), db.GetAssetVersionParams{WorkspaceID: row.WorkspaceID, AssetID: row.OutputAssetID, ID: row.OutputVersionID})
	if err != nil || v.PublicationStatus != "draft" || v.ReviewStatus != "unknown" || v.VerificationStatus != "verified" {
		t.Fatalf("candidate evidence: %+v %v", v, err)
	}
	for _, check := range []struct {
		sql string
		n   int
	}{
		{"SELECT count(*) FROM asset WHERE id=$1", 1},
		{"SELECT count(*) FROM asset_object_receipt WHERE asset_id=$1", 1},
		{"SELECT count(*) FROM asset_audit WHERE asset_id=$1 AND action='training_completed'", 1},
	} {
		if n := dbfx.Count(t, check.sql, row.OutputAssetID); n != check.n {
			t.Fatalf("%s: %d", check.sql, n)
		}
	}
	evaluations, err := x.svc.Queries.ListAssetEvaluations(context.Background(), db.ListAssetEvaluationsParams{WorkspaceID: row.WorkspaceID, ModelVersionID: row.OutputVersionID})
	if err != nil || len(evaluations) != 1 {
		t.Fatalf("evaluations: %+v %v", evaluations, err)
	}
	e := evaluations[0]
	if e.DatasetVersionID != x.f.record.Version.ID || e.DatasetManifest != x.spec.Dataset.ManifestDigest || e.Split != x.spec.EvaluationSplit || e.Protocol != x.spec.EvaluationProtocol || e.CodeSha256 != x.spec.EvaluationCodeSHA256 || e.EnvironmentSha256 != x.spec.EnvironmentSHA256 || e.Device != "synthetic CPU" || e.Source != "executor_reported" || len(e.ContextDigest) != 64 {
		t.Fatalf("unpinned evaluation: %+v", e)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_relation WHERE version_id=$1 AND source_version_id=$2 AND kind='derived_from'", row.OutputVersionID, x.f.record.Version.ID); n != 1 {
		t.Fatal("missing exact lineage")
	}
}

func TestAssetTrainingCancellationAndAuthorityLoss(t *testing.T) {
	for _, cause := range []string{"user", "revoke", "membership", "workspace", "timeout"} {
		t.Run(cause, func(t *testing.T) {
			x := newAssetTrainingTest(t)
			x.approve(t)
			run := x.submit(t)
			id := run.ID.String()
			x.step(t, id)
			x.step(t, id)
			ctx := context.Background()
			ws, actor := parseUUID(x.f.scope.ws), parseUUID(x.f.scope.member)
			switch cause {
			case "user":
				if err := x.svc.Cancel(ctx, ws, run.ID, actor); err != nil {
					t.Fatal(err)
				}
			case "revoke":
				if _, err := x.svc.Authorize(ctx, ws, x.f.record.Asset.ID, x.f.record.Version.ID, parseUUID(x.f.scope.owner), x.spec.Dataset.ManifestDigest, "", false); err != nil {
					t.Fatal(err)
				}
			case "membership":
				dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", ws, actor)
			case "workspace":
				testutil.Call(t, testHandler.DeleteWorkspace, x.f.scope.request("DELETE", "/workspace", x.f.scope.owner, nil)).Want(204)
			case "timeout":
				dbfx.Exec(t, "UPDATE asset_training_run SET created_at=now()-interval '2 minutes' WHERE id=$1", run.ID)
			}
			x.executor.pendingCancel = true
			row := x.step(t, id)
			if row.State != "cancelling" {
				t.Fatalf("stopped before acknowledgement: %+v", row)
			}
			row = x.step(t, id)
			if row.State != "cancelling" {
				t.Fatal(row.State)
			}
			x.executor.pendingCancel = false
			if cause == "workspace" {
				dbfx.Exec(t, "UPDATE asset_training_run SET poll_at=now()-interval '1 second' WHERE id=$1", run.ID)
				if _, err := x.svc.Tick(ctx); err != nil {
					t.Fatal(err)
				}
				if n := dbfx.Count(t, "SELECT count(*) FROM asset_training_run WHERE id=$1", run.ID); n != 0 {
					t.Fatal("deleted workspace cancellation retained after ack")
				}
			} else {
				row = x.step(t, id)
				want := "failed"
				if cause == "user" {
					want = "cancelled"
				}
				if row.State != want {
					t.Fatalf("terminal %s, want %s", row.State, want)
				}
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM asset WHERE id=$1", row.OutputAssetID); n != 0 {
				t.Fatal("cancelled run registered candidate")
			}
		})
	}
}

type trainingReadFault struct {
	service.AssetBytes
	interrupt bool
	onRead    func()
	spans     []assetstore.ByteRange
}
type trainingBrokenReader struct{ io.Reader }

func (r trainingBrokenReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		return n, context.DeadlineExceeded
	}
	return n, err
}
func (b *trainingReadFault) Open(ctx context.Context, key string, span *assetstore.ByteRange) (io.ReadCloser, error) {
	r, err := b.AssetBytes.Open(ctx, key, span)
	if err != nil {
		return nil, err
	}
	if span != nil {
		b.spans = append(b.spans, *span)
	}
	if b.onRead != nil {
		f := b.onRead
		b.onRead = nil
		f()
	}
	if b.interrupt {
		b.interrupt = false
		defer r.Close()
		raw, err := io.ReadAll(io.LimitReader(r, 5))
		if err != nil {
			return nil, err
		}
		return io.NopCloser(trainingBrokenReader{strings.NewReader(string(raw))}), nil
	}
	return r, nil
}
func TestAssetTrainingMaterializationResumeAndPreDispatchAuthority(t *testing.T) {
	for _, mode := range []string{"resume", "revoke_during_copy", "cancel_during_copy", "corrupt_cache"} {
		t.Run(mode, func(t *testing.T) {
			x := newAssetTrainingTest(t)
			x.approve(t)
			run := x.submit(t)
			id := run.ID.String()
			x.step(t, id)
			fault := &trainingReadFault{AssetBytes: x.f.svc.Bytes, interrupt: mode == "resume"}
			x.f.svc.Bytes = fault
			if mode == "revoke_during_copy" {
				fault.onRead = func() {
					_, err := x.svc.Authorize(context.Background(), parseUUID(x.f.scope.ws), x.f.record.Asset.ID, x.f.record.Version.ID, parseUUID(x.f.scope.owner), x.spec.Dataset.ManifestDigest, "", false)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			if mode == "cancel_during_copy" {
				fault.onRead = func() {
					if err := x.svc.Cancel(context.Background(), parseUUID(x.f.scope.ws), run.ID, parseUUID(x.f.scope.member)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if mode == "corrupt_cache" {
				dir := filepath.Join(x.svc.Root, id, "inputs", "dataset")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "data.json"), []byte("tampered"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			row := x.step(t, id)
			switch mode {
			case "resume":
				if row.State != "preparing" {
					t.Fatal(row.State)
				}
				if row = x.step(t, id); row.State != "running" {
					t.Fatalf("resume: %s %s", row.State, row.ErrorCode)
				}
				if len(fault.spans) != 2 || fault.spans[1].Offset != 5 {
					t.Fatalf("did not resume durable partial: %+v", fault.spans)
				}
				raw, err := os.ReadFile(filepath.Join(x.svc.Root, id, "inputs", "dataset", "data.json"))
				if err != nil || string(raw) != x.f.payload {
					t.Fatal("wrong resumed bytes")
				}
			default:
				if row.State != "cancelling" || len(x.executor.jobs) != 0 {
					t.Fatalf("unsafe dispatch: %s %+v", row.State, x.executor.requests)
				}
			}
		})
	}
}

func TestAssetTrainingLeaseFencingAndUnsafeOutput(t *testing.T) {
	x := newAssetTrainingTest(t)
	x.approve(t)
	run := x.submit(t)
	ctx := context.Background()
	claimed, err := x.svc.Queries.ClaimAssetTrainingRun(ctx, db.ClaimAssetTrainingRunParams{RunnerID: x.spec.RunnerID, LeaseToken: dbid.NewV7()})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE asset_training_run SET lease_until=now()-interval '1 second' WHERE id=$1", run.ID)
	replacement, err := x.svc.Queries.ClaimAssetTrainingRun(ctx, db.ClaimAssetTrainingRunParams{RunnerID: x.spec.RunnerID, LeaseToken: dbid.NewV7()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = x.svc.Queries.SaveAssetTrainingProgress(ctx, db.SaveAssetTrainingProgressParams{WorkspaceID: claimed.WorkspaceID, ID: claimed.ID, LeaseToken: claimed.LeaseToken, ExpectedState: "queued", NextState: "preparing"}); err == nil {
		t.Fatal("stale worker committed")
	}
	if replacement.LeaseToken == claimed.LeaseToken {
		t.Fatal("lease not replaced")
	}
	dbfx.Exec(t, "UPDATE asset_training_run SET lease_until=NULL,lease_token=NULL WHERE id=$1", run.ID)
	x.step(t, run.ID.String())
	x.step(t, run.ID.String())
	x.executor.complete = true
	x.executor.outputPath = "../outside.bin"
	x.step(t, run.ID.String())
	row := x.step(t, run.ID.String())
	if row.State != "cancelling" || row.ErrorCode != "output_integrity" {
		t.Fatalf("unsafe output accepted: %+v", row)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset WHERE id=$1", row.OutputAssetID); n != 0 {
		t.Fatal("unsafe candidate created")
	}
}

func TestAssetTrainingHTTPBoundaries(t *testing.T) {
	x := newAssetTrainingTest(t)
	x.approve(t)
	h := *testHandler
	h.AssetTransfers = x.f.svc
	h.AssetTraining = x.svc
	s := x.f.scope
	body := map[string]any{"client_token": uuid.NewString(), "spec": x.spec}
	var out service.TrainingRun
	testutil.Call(t, h.SubmitAssetTraining, s.request("POST", "/runs", s.member, body)).Want(201).JSON(&out)
	for _, source := range []string{"task_token", "cloud_pat"} {
		for _, tc := range []struct {
			h    http.HandlerFunc
			path string
		}{{h.SubmitAssetTraining, "/runs"}, {h.CancelAssetTraining, "/cancel"}, {h.AssetTrainingApproval, "/approval"}} {
			req := s.request("POST", tc.path, s.owner, body, "runId", out.ID.String(), "assetId", x.f.record.Asset.ID.String(), "versionId", x.f.record.Version.ID.String())
			req.Header.Set("X-Actor-Source", source)
			testutil.Call(t, tc.h, req).Want(403)
		}
	}
	other := newAssetTestScope(t)
	testutil.Call(t, h.GetAssetTraining, other.request("GET", "/run", other.owner, nil, "runId", out.ID.String())).Want(404)
	testutil.Call(t, h.GetAssetTraining, s.request("GET", "/run", other.owner, nil, "runId", out.ID.String())).Want(404)
	testutil.Call(t, h.SubmitAssetTraining, s.request("POST", "/runs", s.member, map[string]any{"client_token": "bad", "spec": x.spec})).Want(400)
	disabled := h
	disabled.AssetTraining = nil
	disabled.AssetTransfers = nil
	var caps struct {
		Enabled bool
		Runners []trainingexec.Descriptor
	}
	testutil.Call(t, disabled.AssetTrainingCapabilities, s.request("GET", "/capabilities", s.member, nil)).Want(200).JSON(&caps)
	if caps.Enabled || len(caps.Runners) != 0 {
		t.Fatalf("disabled capabilities: %+v", caps)
	}
	testutil.Call(t, disabled.SubmitAssetTraining, s.request("POST", "/runs", s.member, body)).Want(503)
}

func TestAssetTrainingEmptyInputAndLostOutputCache(t *testing.T) {
	x := newAssetTrainingBytes(t, "")
	x.approve(t)
	x.executor.complete = true
	run := x.submit(t)
	id := run.ID.String()
	x.step(t, id)
	if row := x.step(t, id); row.State != "running" {
		t.Fatal(row.State)
	}
	if row := x.step(t, id); row.State != "collecting" {
		t.Fatal(row.State)
	}
	// The durable executor retains outputs; local execution cache is rebuilt.
	if err := os.RemoveAll(filepath.Join(x.svc.Root, id)); err != nil {
		t.Fatal(err)
	}
	if row := x.step(t, id); row.State != "collecting" || row.ErrorCode != "" {
		t.Fatalf("output restaging: %+v", row)
	}
	if row := x.step(t, id); row.State != "succeeded" {
		t.Fatalf("cache recovery: %+v", row)
	}
}
