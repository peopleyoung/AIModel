package scheduler

import (
	"context"
	"time"
)

type OntologyExtractionReconciler interface {
	TickOntologyExtractions(context.Context) (int, error)
}

func OntologyExtractionJob(service OntologyExtractionReconciler) JobSpec {
	return JobSpec{
		Name: "ontology_extraction_reconcile", Cadence: 5 * time.Second,
		CatchUpMode: CatchUpLatestOnly, CatchUpWindow: 15 * time.Minute,
		RunTimeout: 2 * time.Minute, StaleTimeout: 3 * time.Minute,
		HeartbeatInterval: 5 * time.Second, AllowStaleReentry: true, MaxAttempts: 1,
		Scopes: func(context.Context, time.Time) ([]Scope, error) {
			return []Scope{{Kind: "ontology_extraction", ID: "global"}}, nil
		},
		Handler: func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
			n, err := service.TickOntologyExtractions(ctx)
			return HandlerResult{RowsAffected: int64(n)}, err
		},
	}
}
