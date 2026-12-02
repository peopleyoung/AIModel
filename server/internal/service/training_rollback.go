package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const rollbackProposalLifetime = 10 * time.Minute

// The provider compares the current identity atomically with the requested
// change, uses OperationID for idempotency, and supports lookup by OperationID.
type TrainingRollbackConnector interface {
	InspectTrainingRollback(context.Context, TrainingDeploymentRequest, string) (TrainingRollbackInspection, error)
	SubmitTrainingRollback(context.Context, TrainingRollbackRequest) (TrainingRollbackObservation, error)
	ObserveTrainingRollback(context.Context, TrainingRollbackRequest) (TrainingRollbackObservation, error)
}

type TrainingServingIdentity struct {
	ExternalID          string `json:"external_id"`
	ModelVersionID      string `json:"model_version_id"`
	ModelManifest       string `json:"model_manifest"`
	ProgramDigest       string `json:"program_digest"`
	ConfigurationDigest string `json:"configuration_digest"`
}

type TrainingRollbackInspection struct {
	WorkspaceID string                  `json:"workspace_id"`
	Environment string                  `json:"environment"`
	Service     string                  `json:"service"`
	Current     TrainingServingIdentity `json:"current"`
	Target      TrainingServingIdentity `json:"target"`
	Coverage    int                     `json:"coverage"`
	Feasible    bool                    `json:"feasible"`
	Evidence    string                  `json:"evidence"`
}

type TrainingRollbackBasis struct {
	PauseID          string                     `json:"pause_id"`
	DeploymentID     string                     `json:"deployment_id"`
	ReleaseID        string                     `json:"release_id"`
	G5ReviewID       string                     `json:"g5_review_id"`
	ReleaseDigest    string                     `json:"release_digest"`
	ConnectorVersion string                     `json:"connector_version"`
	PolicyDigest     string                     `json:"policy_digest"`
	ValidationPolicy string                     `json:"validation_policy"`
	Inspection       TrainingRollbackInspection `json:"inspection"`
	Impact           string                     `json:"impact"`
	Plan             string                     `json:"plan"`
}

type TrainingRollbackRequest struct {
	OperationID string
	Basis       TrainingRollbackBasis
}

type TrainingRollbackObservation struct {
	OperationID      string                  `json:"operation_id"`
	WorkspaceID      string                  `json:"workspace_id"`
	Environment      string                  `json:"environment"`
	Service          string                  `json:"service"`
	Serving          TrainingServingIdentity `json:"serving"`
	State            string                  `json:"state"`
	ConnectorVersion string                  `json:"connector_version"`
	PolicyDigest     string                  `json:"policy_digest"`
	ValidationPolicy string                  `json:"validation_policy"`
	HealthEvidence   string                  `json:"health_evidence"`
	ObservedAt       time.Time               `json:"observed_at"`
}

type TrainingRollback struct {
	ID            string                       `json:"id"`
	Basis         TrainingRollbackBasis        `json:"basis"`
	ContentDigest string                       `json:"content_digest"`
	OperationID   string                       `json:"operation_id"`
	State         string                       `json:"state"`
	BlockedReason string                       `json:"blocked_reason"`
	ProposedBy    string                       `json:"proposed_by"`
	ConfirmedBy   string                       `json:"confirmed_by"`
	Reason        string                       `json:"reason"`
	CreatedAt     time.Time                    `json:"created_at"`
	ExpiresAt     time.Time                    `json:"expires_at"`
	ConfirmedAt   *time.Time                   `json:"confirmed_at"`
	Observation   *TrainingRollbackObservation `json:"observation"`
}

type TrainingRollbackDecision struct {
	TrainingReleasePauseInput
	ContentDigest string `json:"content_digest"`
}

type TrainingRollbacks struct {
	DeploymentID  string                `json:"deployment_id"`
	Pause         *TrainingReleasePause `json:"pause"`
	Items         []TrainingRollback    `json:"items"`
	CanPropose    bool                  `json:"can_propose"`
	CanObserve    bool                  `json:"can_observe"`
	CanResume     bool                  `json:"can_resume"`
	BlockedReason string                `json:"blocked_reason"`
}

func rollbackRecord(row db.TrainingRollback) (TrainingRollback, error) {
	var out TrainingRollback
	if json.Unmarshal(row.Document, &out) != nil || out.ID != row.ID.String() || out.Basis.PauseID != row.PauseID.String() ||
		out.OperationID != row.OperationID.String() || out.State != row.State || out.Basis.DeploymentID != row.DeploymentID.String() ||
		out.Basis.Inspection.WorkspaceID != row.WorkspaceID.String() || out.Basis.Inspection.Environment != row.TargetEnvironment ||
		out.Basis.Inspection.Service != row.TargetService || extractionDigest(out.Basis) != out.ContentDigest {
		return out, ErrOntologyExtractionConflict
	}
	return out, nil
}

func validServingIdentity(v TrainingServingIdentity) bool {
	_, err := util.ParseUUID(v.ModelVersionID)
	return err == nil && releaseReference.MatchString(v.ExternalID) && assetSHA.MatchString(v.ModelManifest) &&
		assetSHA.MatchString(v.ProgramDigest) && assetSHA.MatchString(v.ConfigurationDigest)
}

func (s *TrainingDeploymentService) rollbackDeployment(ctx context.Context, q *db.Queries, ws, process, id pgtype.UUID) (TrainingDeployment, error) {
	row, err := q.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: id})
	if err != nil {
		return TrainingDeployment{}, err
	}
	return trainingDeployment(row)
}

func rollbackCurrent(ctx context.Context, q *db.Queries, ws pgtype.UUID, d TrainingDeployment) (*TrainingReleasePause, error) {
	target := d.Plan.Target
	pause, err := activeReleasePause(ctx, q, ws, *target)
	if err != nil || pause == nil {
		return pause, err
	}
	latest, err := q.GetLatestTrainingTargetDeployment(ctx, db.GetLatestTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: target.Environment, TargetService: target.Service,
	})
	if err != nil {
		return nil, err
	}
	current, err := q.GetLastReadyTrainingTargetDeployment(ctx, db.GetLastReadyTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: target.Environment, TargetService: target.Service,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (latest.ID != current.ID || current.ID.String() != d.ID || !target.RollbackReady)) {
		return nil, nil
	}
	return pause, err
}

func (s *TrainingDeploymentService) inspectRollback(ctx context.Context, ws pgtype.UUID, d TrainingDeployment, pause *TrainingReleasePause) (TrainingRollbackBasis, error) {
	connector, ok := s.Connector.(TrainingRollbackConnector)
	if !ok {
		return TrainingRollbackBasis{}, ErrOntologyExtractionConflict
	}
	plan := d.Plan
	if target := s.Releases.target(ctx, ws, plan.Spec); target == nil || *target != *plan.Target {
		return TrainingRollbackBasis{}, ErrOntologyExtractionConflict
	}
	callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
	defer cancel()
	i, err := connector.InspectTrainingRollback(callCtx, d.request(), d.ExternalID)
	if err != nil {
		return TrainingRollbackBasis{}, ErrOntologyExtractionConflict
	}
	current := TrainingServingIdentity{ExternalID: d.ExternalID, ModelVersionID: plan.ModelVersionID, ModelManifest: plan.ModelManifest,
		ProgramDigest: plan.Spec.ProgramDigest, ConfigurationDigest: plan.Spec.ConfigurationDigest}
	if !i.Feasible || i.WorkspaceID != plan.WorkspaceID || i.Environment != plan.Target.Environment || i.Service != plan.Target.Service ||
		!releaseReference.MatchString(i.Evidence) || i.Coverage != d.Coverage || i.Current != current || !validServingIdentity(i.Target) ||
		i.Target.ExternalID != plan.Spec.RollbackDeployment || i.Target.ModelManifest != plan.Target.RollbackModelManifest ||
		i.Target.ProgramDigest != plan.Target.RollbackProgramDigest || i.Target.ConfigurationDigest != plan.Target.RollbackConfigurationDigest {
		return TrainingRollbackBasis{}, ErrOntologyExtractionConflict
	}
	return TrainingRollbackBasis{PauseID: pause.ID, DeploymentID: d.ID, ReleaseID: plan.ID, G5ReviewID: d.ReviewID,
		ReleaseDigest: plan.ContentDigest, ConnectorVersion: plan.Target.ConnectorVersion, PolicyDigest: plan.Target.PolicyDigest,
		ValidationPolicy: plan.Spec.ValidationPolicy, Inspection: i, Impact: plan.Spec.Impact, Plan: plan.Spec.RollbackPlan}, nil
}

func (s *TrainingDeploymentService) ProposeRollback(ctx context.Context, ws, process, id, actor pgtype.UUID) (TrainingRollback, error) {
	var out TrainingRollback
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	if err = requireTrainingDeploymentOperator(ctx, q, ws, actor); err != nil {
		return out, err
	}
	d, err := s.rollbackDeployment(ctx, q, ws, process, id)
	if err != nil {
		return out, err
	}
	p, err := rollbackCurrent(ctx, q, ws, d)
	if err != nil {
		return out, err
	}
	if p == nil {
		return out, ErrOntologyExtractionConflict
	}
	pauseID, _ := util.ParseUUID(p.ID)
	if _, err = q.GetActiveTrainingRollback(ctx, db.GetActiveTrainingRollbackParams{WorkspaceID: ws, PauseID: pauseID}); !errors.Is(err, pgx.ErrNoRows) {
		if err == nil {
			err = ErrOntologyExtractionConflict
		}
		return out, err
	}
	basis, err := s.inspectRollback(ctx, ws, d, p)
	if err != nil {
		return out, err
	}
	now, rollback := time.Now().UTC(), newReviewUUID()
	out = TrainingRollback{ID: rollback.String(), Basis: basis, ContentDigest: extractionDigest(basis), State: "proposed",
		ProposedBy: actor.String(), CreatedAt: now, ExpiresAt: now.Add(rollbackProposalLifetime)}
	if err = q.SaveTrainingRollbackProposal(ctx, db.SaveTrainingRollbackProposalParams{WorkspaceID: ws, ProcessID: process, DeploymentID: id, PauseID: pauseID,
		ID: rollback, TargetEnvironment: basis.Inspection.Environment, TargetService: basis.Inspection.Service, Document: trainingJSON(out)}); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDeploymentService) ConfirmRollback(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID, in TrainingRollbackDecision) (TrainingRollback, error) {
	out, created, err := s.reserveRollback(ctx, ws, process, deployment, id, actor, in)
	if err != nil || !created {
		return out, err
	}
	return s.rollbackResult(ctx, ws, process, deployment, id, actor, true)
}

func (s *TrainingDeploymentService) reserveRollback(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID, in TrainingRollbackDecision) (TrainingRollback, bool, error) {
	var out TrainingRollback
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || !in.Confirmed || !assetSHA.MatchString(in.ContentDigest) || !boundedEvaluationText(in.Reason, 4000) {
		return out, false, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, false, err
	}
	defer tx.Rollback(ctx)
	if err = requireTrainingDeploymentOperator(ctx, q, ws, actor); err != nil {
		return out, false, err
	}
	row, err := q.GetTrainingRollback(ctx, db.GetTrainingRollbackParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment, ID: id})
	if err != nil {
		return out, false, err
	}
	out, err = rollbackRecord(row)
	if err != nil {
		return out, false, err
	}
	if in.ContentDigest != out.ContentDigest {
		return out, false, ErrOntologyExtractionConflict
	}
	if out.OperationID != "" {
		if out.OperationID != op.String() || out.ConfirmedBy != actor.String() || out.Reason != in.Reason {
			return out, false, ErrOntologyExtractionConflict
		}
		return out, false, tx.Commit(ctx)
	}
	if _, ok := s.Connector.(TrainingRollbackConnector); !ok {
		return out, false, ErrOntologyExtractionConflict
	}
	now := time.Now().UTC()
	if out.State != "proposed" || !now.Before(out.ExpiresAt) {
		return out, false, ErrOntologyExtractionConflict
	}
	d, err := s.rollbackDeployment(ctx, q, ws, process, deployment)
	if err != nil {
		return out, false, err
	}
	pause, err := rollbackCurrent(ctx, q, ws, d)
	if err != nil {
		return out, false, err
	}
	if pause == nil || pause.ID != out.Basis.PauseID {
		return out, false, ErrOntologyExtractionConflict
	}
	out.State, out.OperationID, out.ConfirmedBy, out.Reason, out.ConfirmedAt = "dispatching", op.String(), actor.String(), in.Reason, &now
	if err = updateTrainingRollback(ctx, q, row, op, out); err != nil {
		return out, false, err
	}
	return out, true, tx.Commit(ctx)
}

func rollbackConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrOntologyExtractionConflict
	}
	return err
}

func updateTrainingRollback(ctx context.Context, q *db.Queries, row db.TrainingRollback, op pgtype.UUID, out TrainingRollback) error {
	verified := pgtype.Timestamptz{}
	if out.State == "verified" {
		verified = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	return rollbackConflict(q.UpdateTrainingRollback(ctx, db.UpdateTrainingRollbackParams{WorkspaceID: row.WorkspaceID, ProcessID: row.ProcessID,
		DeploymentID: row.DeploymentID, ID: row.ID, OperationID: op, State: out.State, Document: trainingJSON(out), VerifiedAt: verified}))
}

func (s *TrainingDeploymentService) ObserveRollback(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID) (TrainingRollback, error) {
	return s.rollbackResult(ctx, ws, process, deployment, id, actor, false)
}

func (s *TrainingDeploymentService) rollbackResult(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID, dispatch bool) (TrainingRollback, error) {
	var out TrainingRollback
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetTrainingRollback(ctx, db.GetTrainingRollbackParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment, ID: id})
	if err != nil {
		return out, err
	}
	out, err = rollbackRecord(row)
	if err != nil {
		return out, err
	}
	connector, ok := s.Connector.(TrainingRollbackConnector)
	if !row.OperationID.Valid || out.State == "blocked" || out.State == "verified" || !ok {
		return out, tx.Commit(ctx)
	}
	var observation TrainingRollbackObservation
	var callErr error
	req := TrainingRollbackRequest{OperationID: out.OperationID, Basis: out.Basis}
	if dispatch {
		if out.State != "dispatching" && (out.State != "unknown" || out.Observation != nil) {
			return out, tx.Commit(ctx)
		}
		d, err := s.rollbackDeployment(ctx, q, ws, process, deployment)
		if err != nil {
			return out, err
		}
		pause, err := rollbackCurrent(ctx, q, ws, d)
		if err != nil {
			return out, err
		}
		accessErr := requireTrainingDeploymentOperator(ctx, q, ws, actor)
		if accessErr != nil && !errors.Is(accessErr, ErrStageReviewForbidden) {
			return out, accessErr
		}
		if pause == nil || pause.ID != out.Basis.PauseID || !time.Now().Before(out.ExpiresAt) || accessErr != nil {
			out.State, out.BlockedReason = "blocked", "confirmation_changed"
		} else {
			basis, inspectErr := s.inspectRollback(ctx, ws, d, pause)
			if inspectErr != nil || extractionDigest(basis) != out.ContentDigest {
				out.State, out.BlockedReason = "blocked", "confirmation_changed"
			} else {
				callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
				observation, callErr = connector.SubmitTrainingRollback(callCtx, req)
				cancel()
				if observation.State == "ready" {
					observation.State, observation.HealthEvidence = "accepted", ""
				}
				out.recordRollback(observation, callErr)
			}
		}
	} else {
		callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
		observation, callErr = connector.ObserveTrainingRollback(callCtx, req)
		cancel()
		out.recordRollback(observation, callErr)
	}
	if err := updateTrainingRollback(ctx, q, row, row.OperationID, out); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (r TrainingRollback) matchesRollback(o TrainingRollbackObservation) bool {
	i := r.Basis.Inspection
	return r.ConfirmedAt != nil && o.OperationID == r.OperationID && o.WorkspaceID == i.WorkspaceID &&
		o.Environment == i.Environment && o.Service == i.Service && o.ConnectorVersion == r.Basis.ConnectorVersion &&
		o.PolicyDigest == r.Basis.PolicyDigest && o.ValidationPolicy == r.Basis.ValidationPolicy && !o.ObservedAt.Before(*r.ConfirmedAt) &&
		!o.ObservedAt.After(time.Now().Add(time.Minute))
}

func (r TrainingRollback) verifiedRollback(o TrainingRollbackObservation) bool {
	return r.matchesRollback(o) && o.State == "ready" && o.Serving == r.Basis.Inspection.Target && releaseReference.MatchString(o.HealthEvidence)
}

func (r *TrainingRollback) recordRollback(o TrainingRollbackObservation, err error) {
	switch {
	case err != nil:
		r.State, r.BlockedReason = "unknown", "connector_unreachable"
	case !r.matchesRollback(o):
		r.State, r.BlockedReason = "unknown", "observation_mismatch"
	case r.Observation != nil && !o.ObservedAt.After(r.Observation.ObservedAt):
	case r.verifiedRollback(o):
		r.State, r.BlockedReason, r.Observation = "verified", "", &o
	case o.State == "partial" && validServingIdentity(o.Serving),
		(o.State == "accepted" || o.State == "recovering" || o.State == "failed") &&
			(o.Serving == r.Basis.Inspection.Current || o.Serving == r.Basis.Inspection.Target):
		o.HealthEvidence = ""
		r.State, r.BlockedReason, r.Observation = o.State, "", &o
	default:
		r.State, r.BlockedReason = "unknown", "observation_mismatch"
	}
}

func (s *TrainingDeploymentService) ListRollbacks(ctx context.Context, ws, process, deployment, actor pgtype.UUID) (TrainingRollbacks, error) {
	out := TrainingRollbacks{DeploymentID: deployment.String(), Items: []TrainingRollback{}}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	d, err := s.rollbackDeployment(ctx, q, ws, process, deployment)
	if err != nil {
		return out, err
	}
	out.Pause, err = activeReleasePause(ctx, q, ws, *d.Plan.Target)
	if err != nil {
		return out, err
	}
	rows, err := q.ListTrainingRollbacks(ctx, db.ListTrainingRollbacksParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment})
	if err != nil {
		return out, err
	}
	accessErr := requireTrainingDeploymentOperator(ctx, q, ws, actor)
	if accessErr != nil && !errors.Is(accessErr, ErrStageReviewForbidden) {
		return out, accessErr
	}
	_, out.CanObserve = s.Connector.(TrainingRollbackConnector)
	if !out.CanObserve {
		out.BlockedReason = "connector_unavailable"
	}
	var hasOperation bool
	for _, row := range rows {
		item, err := rollbackRecord(row)
		if err != nil {
			return out, err
		}
		if out.Pause != nil && out.Pause.ID == item.Basis.PauseID {
			out.CanResume = out.CanResume || (out.CanObserve && accessErr == nil && item.State == "verified")
			hasOperation = hasOperation || (item.OperationID != "" && item.State != "blocked")
		}
		out.Items = append(out.Items, item)
	}
	if out.Pause == nil && len(rows) > 0 {
		pause, err := q.GetTrainingReleasePause(ctx, db.GetTrainingReleasePauseParams{WorkspaceID: ws, ID: rows[0].PauseID})
		if err != nil {
			return out, err
		}
		history := releasePause(pause)
		out.Pause = &history
	}
	if out.CanObserve && accessErr == nil && !hasOperation {
		current, err := rollbackCurrent(ctx, q, ws, d)
		if err != nil {
			return out, err
		}
		out.CanPropose = current != nil
		if current == nil && out.Pause != nil && out.Pause.ResumedAt == nil {
			out.BlockedReason = "current_service_unconfirmed"
		}
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDeploymentService) ResumeRelease(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID, in TrainingRollbackDecision) (TrainingReleasePause, error) {
	var out TrainingReleasePause
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || !in.Confirmed || !assetSHA.MatchString(in.ContentDigest) || !boundedEvaluationText(in.Reason, 4000) {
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
	row, err := q.GetTrainingRollback(ctx, db.GetTrainingRollbackParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment, ID: id})
	if err != nil {
		return out, err
	}
	r, err := rollbackRecord(row)
	if err != nil {
		return out, err
	}
	if r.State != "verified" || r.ContentDigest != in.ContentDigest || r.Observation == nil {
		return out, ErrOntologyExtractionConflict
	}
	pause, err := q.GetTrainingReleasePause(ctx, db.GetTrainingReleasePauseParams{WorkspaceID: ws, ID: row.PauseID})
	if err != nil {
		return out, err
	}
	if pause.ResumedAt.Valid {
		if pause.ResumedBy != actor || pause.ResumeOperationID != op || pause.ResumeReason.String != in.Reason {
			return out, ErrOntologyExtractionConflict
		}
		return releasePause(pause), tx.Commit(ctx)
	}
	d, err := s.rollbackDeployment(ctx, q, ws, process, deployment)
	if err != nil {
		return out, err
	}
	if target := s.Releases.target(ctx, ws, d.Plan.Spec); target == nil || *target != *d.Plan.Target {
		return out, ErrOntologyExtractionConflict
	}
	connector, ok := s.Connector.(TrainingRollbackConnector)
	if !ok {
		return out, ErrOntologyExtractionConflict
	}
	callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
	live, err := connector.ObserveTrainingRollback(callCtx, TrainingRollbackRequest{OperationID: r.OperationID, Basis: r.Basis})
	cancel()
	if err != nil || !r.verifiedRollback(live) || live.ObservedAt.Before(r.Observation.ObservedAt) {
		return out, ErrOntologyExtractionConflict
	}
	count, err := q.ResumeTrainingRelease(ctx, db.ResumeTrainingReleaseParams{WorkspaceID: ws, ID: pause.ID, ResumedBy: actor,
		ResumeOperationID: op, ResumeReason: pgtype.Text{String: in.Reason, Valid: true}})
	if err != nil {
		return out, rollbackConflict(err)
	}
	if count != 1 {
		return out, ErrOntologyExtractionConflict
	}
	pause, err = q.GetTrainingReleasePause(ctx, db.GetTrainingReleasePauseParams{WorkspaceID: ws, ID: pause.ID})
	if err != nil {
		return out, err
	}
	return releasePause(pause), tx.Commit(ctx)
}
