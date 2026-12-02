package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

type preannotationCVATFixture struct {
	snapshot     pa.CVATSnapshot
	writes       int
	status       string
	statuses     []string
	loseResponse bool
}

func (f *preannotationCVATFixture) Snapshot(context.Context, string) (pa.CVATSnapshot, error) {
	return f.snapshot, nil
}
func (f *preannotationCVATFixture) ImportStatus(context.Context, string) (string, error) {
	if len(f.statuses) > 0 {
		status := f.statuses[0]
		f.statuses = f.statuses[1:]
		return status, nil
	}
	return f.status, nil
}
func (f *preannotationCVATFixture) SubmitProtectedImport(_ context.Context, _, _, baselineDigest string, w pa.Workflow, labels []pa.CVATLabel) error {
	if pa.SnapshotDigest(f.snapshot) != baselineDigest {
		return ErrPreannotationConflict
	}
	f.writes++
	expected, e := pa.ExpectedAnnotations(w, labels)
	if e != nil {
		return e
	}
	for _, s := range expected {
		f.snapshot.Shapes = append(f.snapshot.Shapes, pa.CVATShape{Frame: s.Frame, LabelID: s.LabelID, Type: "rectangle", Points: s.Points[:]})
	}
	f.status = "finished"
	if f.loseResponse {
		return errors.New("response lost after CVAT accepted import")
	}
	return nil
}
func preannotationFixture(t *testing.T) (principalFixture, *PreannotationService, PreannotationCreate, *preannotationCVATFixture) {
	t.Helper()
	f, w, issue, agent := wakeFixture(t)
	f.Exec(t, "UPDATE agent_runtime SET provider='native' WHERE id=(SELECT runtime_id FROM agent WHERE id=$1)", agent)
	cvat := &preannotationCVATFixture{snapshot: pa.CVATSnapshot{Frames: []pa.CVATFrame{{Name: "001.jpg", Width: 2560, Height: 100}}, Labels: []pa.CVATLabel{{ID: 7, Name: "copper"}}}}
	in := PreannotationCreate{ID: dbid.NewV7(), WorkspaceID: parseTestUUID(t, f.WorkspaceID), IssueID: issue, AgentID: parseTestUUID(t, agent), AccountableUserID: parseTestUUID(t, f.UserID), ConnectionName: "cvat", CVATTaskID: "391", Instructions: "Mark copper defects. Ambiguous regions need review.", Labels: []string{"copper"}, Items: []pa.Item{{AttachmentID: util.UUIDToString(dbid.NewV7()), Filename: "001.jpg", SHA256: strings.Repeat("a", 64), Width: 2560, Height: 100}}, ModelConfig: []byte(`{"fixture":"encrypted model"}`), Baseline: cvat.snapshot}
	s := &PreannotationService{Tasks: w.Tasks, Connection: func(string, string) (PreannotationCVAT, error) { return cvat, nil }, ValidateSource: func(context.Context, db.PreannotationWorkflow, pa.Item) error { return nil }}
	f.Cleanup(t, "DELETE FROM preannotation_workflow WHERE id=$1", in.ID)
	f.Cleanup(t, "DELETE FROM preannotation_item WHERE workflow_id=$1", in.ID)
	f.Cleanup(t, "DELETE FROM preannotation_unit WHERE workflow_id=$1", in.ID)
	return f, s, in, cvat
}
func TestPreannotationConcurrentClaimCrashRecoveryAndVerifiedImport(t *testing.T) {
	f, s, in, cvat := preannotationFixture(t)
	ctx := context.Background()
	progress, e := s.Create(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	replay, e := s.Create(ctx, in)
	if e != nil || replay.ID != progress.ID {
		t.Fatalf("create replay: %+v %v", replay, e)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.Tick(ctx) }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	progress, e = s.Status(ctx, in.WorkspaceID, in.ID)
	if e != nil || progress.ActiveTaskID == "" || progress.TotalUnits != 2 {
		t.Fatalf("no bounded assignment: %+v %v", progress, e)
	}
	first := progress.ActiveTaskID
	for crop := 0; crop < 2; crop++ {
		taskID := parseTestUUID(t, progress.ActiveTaskID)
		f.Exec(t, "UPDATE agent_task_queue SET status='running',attempt=1,dispatched_at=now() WHERE id=$1", taskID)
		result := pa.Result{Status: pa.ItemDetected, Boxes: []pa.Box{{Label: "copper", X1: 10, Y1: 10, X2: 20, Y2: 20}}}
		digest, e := s.Submit(ctx, in.WorkspaceID, taskID, result)
		if e != nil {
			t.Fatal(e)
		}
		again, e := s.Submit(ctx, in.WorkspaceID, taskID, result)
		if e != nil || again != digest {
			t.Fatalf("result replay: %s %v", again, e)
		}
		result.Boxes[0].X2 = 30
		if _, e = s.Submit(ctx, in.WorkspaceID, taskID, result); !errors.Is(e, ErrPreannotationConflict) {
			t.Fatalf("different result replaced receipt: %v", e)
		}
		f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", taskID)
		// A new service instance simulates API process restart. No in-memory cursor.
		s = &PreannotationService{Tasks: s.Tasks, Connection: s.Connection, ValidateSource: s.ValidateSource}
		if e = s.Tick(ctx); e != nil {
			t.Fatal(e)
		}
		progress, e = s.Status(ctx, in.WorkspaceID, in.ID)
		if e != nil {
			t.Fatal(e)
		}
		if crop == 0 && progress.ActiveTaskID == first {
			t.Fatal("continuation reused the finished task")
		}
	}
	if progress.Status != "validating" || progress.FinishedUnits != 2 || progress.Counts.Detected != 1 {
		t.Fatalf("full gate not reached: %+v", progress)
	}
	cvat.loseResponse = true
	cvat.statuses = []string{"unknown", "finished"}
	if e = s.Tick(ctx); e == nil {
		t.Fatal("fixture did not lose import response")
	}
	for i := range 2 {
		f.Exec(t, "UPDATE preannotation_workflow SET next_attempt_at=now()-interval '1 second' WHERE id=$1", in.ID)
		if e = s.Tick(ctx); e != nil {
			t.Fatal(e)
		}
		progress, e = s.Status(ctx, in.WorkspaceID, in.ID)
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 && progress.Status != "importing" {
			t.Fatalf("temporarily unknown import was not kept for polling: %+v", progress)
		}
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	progress, e = s.Status(ctx, in.WorkspaceID, in.ID)
	if e != nil || progress.Status != "ready_for_human_review" || progress.Enabled || cvat.writes != 1 || len(cvat.snapshot.Shapes) != 2 || len(progress.ImportReceipt) == 0 {
		t.Fatalf("import did not reconcile once: %+v writes=%d error=%v", progress, cvat.writes, e)
	}
}

func TestPreannotationCancelledCropCannotCommitAndResumeRetriesOnlyThatCrop(t *testing.T) {
	f, s, in, _ := preannotationFixture(t)
	ctx := context.Background()
	if _, e := s.Create(ctx, in); e != nil {
		t.Fatal(e)
	}
	if e := s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	progress, e := s.Status(ctx, in.WorkspaceID, in.ID)
	if e != nil {
		t.Fatal(e)
	}
	task := parseTestUUID(t, progress.ActiveTaskID)
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled' WHERE id=$1", task)
	if _, e = s.Submit(ctx, in.WorkspaceID, task, pa.Result{Status: pa.ItemNoDetection, Boxes: []pa.Box{}}); !errors.Is(e, ErrPreannotationConflict) {
		t.Fatalf("cancelled task committed crop: %v", e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	progress, e = s.Status(ctx, in.WorkspaceID, in.ID)
	if e != nil || progress.Status != "paused" {
		t.Fatalf("cancel did not pause: %+v %v", progress, e)
	}
	if _, e = s.Control(ctx, in.WorkspaceID, in.ID, in.AccountableUserID, "resume"); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	progress, e = s.Status(ctx, in.WorkspaceID, in.ID)
	if e != nil || progress.Status != "annotating" || progress.ActiveTaskID == "" || progress.ActiveTaskID == util.UUIDToString(task) {
		t.Fatalf("explicit resume did not retry crop: %+v %v", progress, e)
	}
}

type readOnlyPreannotationCVAT struct {
	PreannotationCVAT
}

func TestPreannotationUnprotectedTargetWaitsForManualDelivery(t *testing.T) {
	f, s, in, cvat := preannotationFixture(t)
	ctx := context.Background()
	if _, err := s.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE preannotation_workflow SET status='validating' WHERE id=$1", in.ID)
	f.Exec(t, "UPDATE preannotation_item SET status='detected', coverage='[{\"width\":2560,\"height\":100}]', annotations='[{\"label\":\"copper\",\"x1\":10,\"y1\":10,\"x2\":20,\"y2\":20}]' WHERE workflow_id=$1", in.ID)
	s.Connection = func(string, string) (PreannotationCVAT, error) {
		return readOnlyPreannotationCVAT{cvat}, nil
	}

	if err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	progress, err := s.Status(ctx, in.WorkspaceID, in.ID)
	if err != nil || progress.Status != "awaiting_manual_delivery" || progress.Enabled || progress.ImportRequestID != "" || cvat.writes != 0 {
		t.Fatalf("unprotected target must wait for manual delivery: %+v, writes=%d, err=%v", progress, cvat.writes, err)
	}
	if _, err = s.ExportDelivery(ctx, in.WorkspaceID, in.ID, in.AccountableUserID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Control(ctx, in.WorkspaceID, in.ID, in.AccountableUserID, "verify-delivery"); !errors.Is(err, ErrPreannotationConflict) {
		t.Fatalf("delivery without readback matches must not get a receipt: %v", err)
	}
	cvat.snapshot.Shapes = []pa.CVATShape{{Frame: 0, LabelID: 7, Type: "rectangle", Points: []float64{10, 10, 20, 20}}}
	delivered, err := s.Control(ctx, in.WorkspaceID, in.ID, in.AccountableUserID, "verify-delivery")
	if err != nil || delivered.Status != "ready_for_human_review" || !strings.Contains(string(delivered.ImportReceipt), `"manual"`) || cvat.writes != 0 {
		t.Fatalf("readback did not verify manual delivery: %+v, writes=%d, err=%v", delivered, cvat.writes, err)
	}
	retry, err := s.Control(ctx, in.WorkspaceID, in.ID, in.AccountableUserID, "verify-delivery")
	if err != nil || string(retry.ImportReceipt) != string(delivered.ImportReceipt) {
		t.Fatalf("retry changed the original delivery receipt: %+v, err=%v", retry, err)
	}
}
