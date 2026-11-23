package scheduler

import (
	"context"
	"time"
)

// Workflows, crop receipts and import intents survive process/scheduler restarts.
// A scheduler occurrence is only a wakeup; workflow leases fence actual work.
func PreannotationJob(dispatcher IssueWakeupDispatcher) JobSpec {
	return JobSpec{Name: "preannotation_dispatch", Cadence: 10 * time.Second, CatchUpMode: CatchUpLatestOnly, CatchUpWindow: time.Hour, RunTimeout: 90 * time.Second, StaleTimeout: 2 * time.Minute, HeartbeatInterval: 10 * time.Second, AllowStaleReentry: true, MaxAttempts: 1, Scopes: StaticScopes(ScopeGlobal), Handler: func(ctx context.Context, _ HandlerInput) (HandlerResult, error) {
		return HandlerResult{}, dispatcher.Tick(ctx)
	}}
}
