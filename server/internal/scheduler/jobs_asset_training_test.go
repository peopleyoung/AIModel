package scheduler

import (
	"context"
	"testing"
	"time"
)

type testTrainingReconciler struct{ called string }

func (*testTrainingReconciler) RunnerIDs() []string { return []string{"node-a", "node-b"} }
func (s *testTrainingReconciler) TickRunner(_ context.Context, id string) (int, error) {
	s.called = id
	return 1, nil
}
func TestAssetTrainingJobScopesByConfiguredRunner(t *testing.T) {
	s := &testTrainingReconciler{}
	job := AssetTrainingJob(s)
	scopes, err := job.Scopes(context.Background(), time.Now())
	if err != nil || len(scopes) != 2 || scopes[0] == scopes[1] || scopes[0].Kind != "asset_training_runner" {
		t.Fatalf("scopes: %+v %v", scopes, err)
	}
	out, err := job.Handler(context.Background(), HandlerInput{Scope: scopes[1]})
	if err != nil || out.RowsAffected != 1 || s.called != "node-b" {
		t.Fatalf("runner dispatch %+v %v", out, err)
	}
}
