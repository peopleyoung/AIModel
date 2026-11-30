package scheduler

import (
	"context"
	"time"
)

type AssetTrainingReconciler interface {
	RunnerIDs() []string
	TickRunner(context.Context, string) (int, error)
}

func AssetTrainingJob(service AssetTrainingReconciler) JobSpec {
	return JobSpec{Name: "asset_training_reconcile", Cadence: 15 * time.Second, CatchUpMode: CatchUpLatestOnly, CatchUpWindow: time.Hour, RunTimeout: 10 * time.Minute, StaleTimeout: 11 * time.Minute, HeartbeatInterval: 15 * time.Second, AllowStaleReentry: true, MaxAttempts: 1, Scopes: func(_ context.Context, _ time.Time) ([]Scope, error) {
		items := []Scope{}
		for _, id := range service.RunnerIDs() {
			items = append(items, Scope{Kind: "asset_training_runner", ID: id})
		}
		return items, nil
	}, Handler: func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		n, err := service.TickRunner(ctx, in.Scope.ID)
		return HandlerResult{RowsAffected: int64(n)}, err
	}}
}
