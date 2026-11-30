package scheduler

import (
	"context"
	"time"
)

type AssetSweeper interface {
	Sweep(context.Context) (int, error)
}

// The scheduler is a wakeup only; transfer/cleanup rows own their durable
// leases and remain recoverable after a missed occurrence or process restart.
func AssetCleanupJob(sweeper AssetSweeper) JobSpec {
	return JobSpec{Name: "asset_storage_cleanup", Cadence: time.Minute, CatchUpMode: CatchUpLatestOnly, CatchUpWindow: time.Hour, RunTimeout: 4 * time.Minute, StaleTimeout: 5 * time.Minute, HeartbeatInterval: 15 * time.Second, AllowStaleReentry: true, MaxAttempts: 1, Scopes: StaticScopes(ScopeGlobal), Handler: func(ctx context.Context, _ HandlerInput) (HandlerResult, error) {
		_, err := sweeper.Sweep(ctx)
		return HandlerResult{}, err
	}}
}
