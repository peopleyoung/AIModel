package service

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Advance must atomically compare the previous live deployment and expand to
// the request's exact approved coverage using DeploymentID for idempotency.
type TrainingRolloutConnector interface {
	Advance(context.Context, TrainingDeploymentRequest, TrainingDeploymentObservation) (TrainingDeploymentObservation, error)
}

type TrainingReleasePauseInput struct {
	ClientToken string `json:"client_token"`
	Reason      string `json:"reason"`
	Confirmed   bool   `json:"confirmed"`
}

type TrainingReleasePause struct {
	ID                string     `json:"id"`
	DeploymentID      string     `json:"deployment_id"`
	TargetEnvironment string     `json:"target_environment"`
	TargetService     string     `json:"target_service"`
	PausedBy          string     `json:"paused_by"`
	Source            string     `json:"source"`
	Reason            string     `json:"reason"`
	CreatedAt         time.Time  `json:"created_at"`
	ResumedAt         *time.Time `json:"resumed_at"`
	ResumedBy         string     `json:"resumed_by"`
	ResumeOperationID string     `json:"resume_operation_id"`
	ResumeReason      string     `json:"resume_reason"`
}

func releasePause(row db.TrainingReleasePause) TrainingReleasePause {
	out := TrainingReleasePause{ID: row.ID.String(), DeploymentID: row.DeploymentID.String(), TargetEnvironment: row.TargetEnvironment,
		TargetService: row.TargetService, PausedBy: row.PausedBy.String(), Source: row.Source, Reason: row.Reason, CreatedAt: row.CreatedAt.Time}
	if row.ResumedAt.Valid {
		out.ResumedAt, out.ResumedBy, out.ResumeOperationID, out.ResumeReason = &row.ResumedAt.Time, row.ResumedBy.String(), row.ResumeOperationID.String(), row.ResumeReason.String
	}
	return out
}

func activeReleasePause(ctx context.Context, q *db.Queries, ws pgtype.UUID, target TrainingReleaseTarget) (*TrainingReleasePause, error) {
	row, err := q.GetActiveTrainingReleasePause(ctx, db.GetActiveTrainingReleasePauseParams{
		WorkspaceID: ws, TargetEnvironment: target.Environment, TargetService: target.Service,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := releasePause(row)
	return &out, nil
}

func (s *TrainingDeploymentService) Pause(ctx context.Context, ws, process, deployment, actor pgtype.UUID, in TrainingReleasePauseInput) (TrainingReleasePause, error) {
	var out TrainingReleasePause
	id, err := util.ParseUUID(in.ClientToken)
	if err != nil || !in.Confirmed || !boundedEvaluationText(in.Reason, 4000) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	if err = requireTrainingDeploymentOperator(ctx, q, ws, actor); err != nil {
		return out, err
	}
	d, err := q.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: deployment})
	if err != nil {
		return out, err
	}
	prior, err := q.GetTrainingReleasePause(ctx, db.GetTrainingReleasePauseParams{WorkspaceID: ws, ID: id})
	if err == nil {
		if prior.Source != "manual" || prior.DeploymentID != deployment || prior.PausedBy != actor || prior.Reason != in.Reason {
			return out, ErrOntologyExtractionConflict
		}
		return releasePause(prior), tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	current, err := activeReleasePause(ctx, q, ws, TrainingReleaseTarget{Environment: d.TargetEnvironment, Service: d.TargetService})
	if err != nil {
		return out, err
	}
	if current != nil {
		return out, ErrOntologyExtractionConflict
	}
	row, err := q.SaveTrainingReleasePause(ctx, db.SaveTrainingReleasePauseParams{
		WorkspaceID: ws, ID: id, DeploymentID: deployment, TargetEnvironment: d.TargetEnvironment,
		TargetService: d.TargetService, PausedBy: actor, Source: "manual", Reason: in.Reason,
	})
	if err != nil {
		return out, err
	}
	return releasePause(row), tx.Commit(ctx)
}

func requireTrainingDeploymentOperator(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID) error {
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return err
	}
	if member.Role != "owner" && member.Role != "admin" {
		return ErrStageReviewForbidden
	}
	return nil
}

func (s *TrainingDeploymentService) Advance(ctx context.Context, ws, process, previous, actor pgtype.UUID, in TrainingDeploymentInput) (TrainingDeployment, error) {
	out, created, err := s.reserve(ctx, ws, process, actor, previous, in)
	if err != nil || !created {
		return out, err
	}
	return s.dispatch(ctx, ws, process, actor, out)
}

// The latest operation for the target must be the ready predecessor. A later
// reservation, even from another process, cannot be bypassed with an old ID.
func rolloutPredecessor(ctx context.Context, q *db.Queries, ws, process, review, previous, reserved pgtype.UUID, plan TrainingReleaseRevision) (TrainingDeployment, error) {
	var out TrainingDeployment
	latest, err := q.GetLatestTrainingTargetDeployment(ctx, db.GetLatestTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: plan.Target.Environment, TargetService: plan.Target.Service,
	})
	if err != nil {
		return out, err
	}
	if (latest.ID != previous && latest.ID != reserved) || latest.ProcessID != process || latest.ReviewID != review {
		return out, ErrOntologyExtractionConflict
	}
	row, err := q.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: previous})
	if err != nil {
		return out, err
	}
	out, err = trainingDeployment(row)
	if err != nil {
		return out, err
	}
	if row.ReviewID != review || out.Plan.ContentDigest != plan.ContentDigest || out.State != "ready" ||
		out.Observation == nil || out.Batch+1 >= len(plan.Spec.Batches) {
		return out, ErrOntologyExtractionConflict
	}
	lastServing, err := q.GetLastReadyTrainingTargetDeployment(ctx, db.GetLastReadyTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: plan.Target.Environment, TargetService: plan.Target.Service,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrOntologyExtractionConflict
		}
		return out, err
	}
	if lastServing.ID != previous {
		return out, ErrOntologyExtractionConflict
	}
	return out, nil
}

func (s *TrainingDeploymentService) submitBatch(ctx context.Context, out TrainingDeployment, previous *TrainingDeployment) (TrainingDeploymentObservation, error) {
	callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
	defer cancel()
	if previous == nil {
		return s.Connector.Submit(callCtx, out.request())
	}
	connector, ok := s.Connector.(TrainingRolloutConnector)
	if !ok {
		return TrainingDeploymentObservation{}, ErrOntologyExtractionConflict
	}
	live, err := s.Connector.Observe(callCtx, previous.request(), previous.ExternalID)
	if err != nil || live.State != "ready" || !previous.matchesObservation(live) || live.ObservedAt.Before(previous.Observation.ObservedAt) {
		return TrainingDeploymentObservation{}, errBatchPredecessorUnverified
	}
	return connector.Advance(callCtx, out.request(), live)
}

var errBatchPredecessorUnverified = errors.New("previous batch is not verified healthy at approved coverage")
