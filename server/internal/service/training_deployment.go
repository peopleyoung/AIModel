package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const deploymentCallTimeout = 8 * time.Second

// TrainingDeploymentConnector is installed by trusted server wiring. Submit
// must use DeploymentID as the external idempotency key. Observe must support
// read-only lookup by that key even when Submit never returned an external ID.
type TrainingDeploymentConnector interface {
	Submit(context.Context, TrainingDeploymentRequest) (TrainingDeploymentObservation, error)
	Observe(context.Context, TrainingDeploymentRequest, string) (TrainingDeploymentObservation, error)
}

type TrainingDeploymentRequest struct {
	DeploymentID string
	Plan         TrainingReleaseRevision
	Coverage     int
}

type TrainingDeploymentObservation struct {
	DeploymentID        string    `json:"deployment_id"`
	ExternalID          string    `json:"external_id"`
	WorkspaceID         string    `json:"workspace_id"`
	TargetEnvironment   string    `json:"target_environment"`
	TargetService       string    `json:"target_service"`
	ModelVersionID      string    `json:"model_version_id"`
	ModelManifest       string    `json:"model_manifest"`
	ProgramDigest       string    `json:"program_digest"`
	ConfigurationDigest string    `json:"configuration_digest"`
	Coverage            int       `json:"coverage"`
	ReleaseDigest       string    `json:"release_digest"`
	ConnectorVersion    string    `json:"connector_version"`
	PolicyDigest        string    `json:"policy_digest"`
	ValidationPolicy    string    `json:"validation_policy"`
	State               string    `json:"state"`
	HealthEvidence      string    `json:"health_evidence"`
	ObservedAt          time.Time `json:"observed_at"`
}

type TrainingDeploymentInput struct {
	ReleaseID     string `json:"release_id"`
	ContentDigest string `json:"content_digest"`
	ReviewID      string `json:"review_id"`
	ClientToken   string `json:"client_token"`
	Reason        string `json:"reason"`
	Confirmed     bool   `json:"confirmed"`
}

type TrainingDeployment struct {
	ID                string                         `json:"id"`
	OperationID       string                         `json:"operation_id"`
	InitiatedBy       string                         `json:"initiated_by"`
	ApprovedBy        string                         `json:"approved_by"`
	ApprovalOperation string                         `json:"approval_operation"`
	ReviewID          string                         `json:"review_id"`
	Plan              TrainingReleaseRevision        `json:"plan"`
	Coverage          int                            `json:"coverage"`
	State             string                         `json:"state"`
	BlockedReason     string                         `json:"blocked_reason"`
	ExternalID        string                         `json:"external_id"`
	Observation       *TrainingDeploymentObservation `json:"observation"`
	Reason            string                         `json:"reason"`
	CreatedAt         time.Time                      `json:"created_at"`
}

type TrainingDeployments struct {
	WorkspaceID   string               `json:"workspace_id"`
	ProcessID     string               `json:"process_id"`
	Items         []TrainingDeployment `json:"items"`
	CanSubmit     bool                 `json:"can_submit"`
	CanObserve    bool                 `json:"can_observe"`
	BlockedReason string               `json:"blocked_reason"`
}

type TrainingDeploymentService struct {
	Releases  *TrainingReleaseService
	Connector TrainingDeploymentConnector
}

func trainingDeployment(row db.TrainingDeployment) (TrainingDeployment, error) {
	var v TrainingDeployment
	if json.Unmarshal(row.Document, &v) != nil || v.ID != row.ID.String() || v.OperationID != row.OperationID.String() ||
		v.Plan.WorkspaceID != row.WorkspaceID.String() || v.Plan.ProcessID != row.ProcessID.String() ||
		v.InitiatedBy != row.InitiatedBy.String() || v.ReviewID != row.ReviewID.String() || v.State != row.State ||
		v.Plan.Target == nil || v.Plan.Target.Environment != row.TargetEnvironment || v.Plan.Target.Service != row.TargetService ||
		extractionDigest(v.Plan.TrainingReleaseBasis) != v.Plan.ContentDigest ||
		!validTrainingReleaseSpec(v.Plan.Spec) || v.Coverage != v.Plan.Spec.Batches[0] {
		return v, ErrOntologyExtractionConflict
	}
	return v, nil
}

func (s *TrainingDeploymentService) approval(ctx context.Context, q *db.Queries, ws, process, actor, review pgtype.UUID, releaseID, digest string) (*TrainingReleaseRevision, StageReviewEvent, error) {
	view, err := s.Releases.view(ctx, q, ws, process, actor)
	if err != nil {
		return nil, StageReviewEvent{}, err
	}
	if view.State != "approved" || view.Current == nil || view.Current.ID != releaseID || view.Current.ContentDigest != digest ||
		len(view.Reviews) == 0 || view.Reviews[0].ID != review.String() {
		return nil, StageReviewEvent{}, ErrOntologyExtractionConflict
	}
	if err = s.Releases.Datasets.Processes.reviews().RequireApproval(ctx, q, ws, review, actor, view.Current.binding(process)); err != nil {
		return nil, StageReviewEvent{}, err
	}
	events := view.Reviews[0].Events
	return view.Current, events[len(events)-1], nil
}

func (s *TrainingDeploymentService) Submit(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingDeploymentInput) (TrainingDeployment, error) {
	out, created, err := s.reserve(ctx, ws, process, actor, in)
	if err != nil || !created {
		return out, err
	}
	return s.dispatch(ctx, ws, process, actor, out)
}

func (s *TrainingDeploymentService) reserve(ctx context.Context, ws, process, actor pgtype.UUID, in TrainingDeploymentInput) (TrainingDeployment, bool, error) {
	var out TrainingDeployment
	op, opErr := util.ParseUUID(in.ClientToken)
	review, reviewErr := util.ParseUUID(in.ReviewID)
	release, releaseErr := util.ParseUUID(in.ReleaseID)
	if opErr != nil || reviewErr != nil || releaseErr != nil || !assetSHA.MatchString(in.ContentDigest) ||
		!in.Confirmed || !boundedEvaluationText(in.Reason, 4000) {
		return out, false, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, false, err
	}
	defer tx.Rollback(ctx)
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return out, false, err
	}
	if member.Role != "owner" && member.Role != "admin" {
		return out, false, ErrStageReviewForbidden
	}
	digest := extractionDigest(in)
	prior, err := q.FindTrainingDeploymentOperation(ctx, db.FindTrainingDeploymentOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if prior.ProcessID != process || prior.InitiatedBy != actor || prior.RequestDigest != digest {
			return out, false, ErrOntologyExtractionConflict
		}
		out, err = trainingDeployment(prior)
		if err != nil {
			return out, false, err
		}
		return out, false, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, false, err
	}
	plan, approval, err := s.approval(ctx, q, ws, process, actor, review, release.String(), in.ContentDigest)
	if err != nil {
		return out, false, err
	}
	if s.Connector == nil {
		return out, false, ErrOntologyExtractionConflict
	}
	id := newReviewUUID()
	out = TrainingDeployment{
		ID: id.String(), InitiatedBy: actor.String(), ApprovedBy: approval.ActorID, ApprovalOperation: approval.OperationID,
		ReviewID: review.String(), OperationID: op.String(), Plan: *plan, Coverage: plan.Spec.Batches[0],
		State: "dispatching", Reason: in.Reason, CreatedAt: time.Now().UTC(),
	}
	count, err := q.SaveTrainingDeployment(ctx, db.SaveTrainingDeploymentParams{
		WorkspaceID: ws, ProcessID: process, ID: id, OperationID: op, ReviewID: review, InitiatedBy: actor,
		TargetEnvironment: plan.Target.Environment, TargetService: plan.Target.Service,
		RequestDigest: digest, Document: trainingJSON(out),
	})
	if err != nil {
		return out, false, err
	}
	if count != 1 {
		return out, false, ErrOntologyExtractionConflict
	}
	return out, true, tx.Commit(ctx)
}

// The reserved operation is durable before any external write. Only the
// request that committed that reservation may submit. A repeat can only read it.
func (s *TrainingDeploymentService) dispatch(ctx context.Context, ws, process, actor pgtype.UUID, reserved TrainingDeployment) (TrainingDeployment, error) {
	id, err := util.ParseUUID(reserved.ID)
	if err != nil {
		return reserved, err
	}
	review, err := util.ParseUUID(reserved.ReviewID)
	if err != nil {
		return reserved, err
	}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return reserved, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: id})
	if err != nil {
		return reserved, err
	}
	out, err := trainingDeployment(row)
	if err != nil || (out.State != "dispatching" && (out.State != "unknown" || out.Observation != nil)) {
		return out, err
	}
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return out, err
	}
	_, approval, err := s.approval(ctx, q, ws, process, actor, review, reserved.Plan.ID, reserved.Plan.ContentDigest)
	switch {
	case err != nil && !errors.Is(err, ErrOntologyExtractionConflict) && !errors.Is(err, pgx.ErrNoRows):
		return out, err
	case err != nil || approval.OperationID != out.ApprovalOperation || (member.Role != "owner" && member.Role != "admin"):
		out.State, out.BlockedReason = "blocked", "approval_changed"
	default:
		callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
		observation, callErr := s.Connector.Submit(callCtx, out.request())
		cancel()
		// An acknowledgement can establish acceptance. Readiness requires
		// a separate query of the observed service.
		if observation.State == "ready" {
			observation.State, observation.HealthEvidence = "accepted", ""
		}
		out.record(observation, callErr)
	}
	if err = updateTrainingDeployment(ctx, q, row, out); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (d TrainingDeployment) request() TrainingDeploymentRequest {
	return TrainingDeploymentRequest{DeploymentID: d.ID, Plan: d.Plan, Coverage: d.Coverage}
}

func (d *TrainingDeployment) record(o TrainingDeploymentObservation, err error) {
	switch {
	case err != nil:
		d.State, d.BlockedReason = "unknown", "connector_unreachable"
		return
	case o.State == "not_found" && o.DeploymentID == d.ID:
		d.State, d.BlockedReason = "unknown", "operation_unconfirmed"
		return
	case !d.matchesObservation(o):
		d.State, d.BlockedReason = "unknown", "observation_mismatch"
		return
	case d.Observation != nil && !o.ObservedAt.After(d.Observation.ObservedAt):
		return
	}
	d.State, d.ExternalID, d.BlockedReason, d.Observation = o.State, o.ExternalID, "", &o
}

func (d TrainingDeployment) matchesObservation(o TrainingDeploymentObservation) bool {
	plan := d.Plan
	if o.DeploymentID != d.ID || o.WorkspaceID != plan.WorkspaceID || !releaseReference.MatchString(o.ExternalID) ||
		(d.ExternalID != "" && d.ExternalID != o.ExternalID) || o.TargetEnvironment != plan.Target.Environment ||
		o.TargetService != plan.Target.Service || o.ModelVersionID != plan.ModelVersionID || o.ModelManifest != plan.ModelManifest ||
		o.ProgramDigest != plan.Spec.ProgramDigest || o.ConfigurationDigest != plan.Spec.ConfigurationDigest ||
		o.ReleaseDigest != plan.ContentDigest || o.ConnectorVersion != plan.Target.ConnectorVersion ||
		o.PolicyDigest != plan.Target.PolicyDigest || o.ValidationPolicy != plan.Spec.ValidationPolicy || o.Coverage < 0 || o.Coverage > d.Coverage ||
		o.ObservedAt.Before(d.CreatedAt) || o.ObservedAt.After(time.Now().Add(time.Minute)) {
		return false
	}
	switch o.State {
	case "accepted", "deploying", "unhealthy", "failed":
		return o.HealthEvidence == ""
	case "ready":
		return o.Coverage == d.Coverage && releaseReference.MatchString(o.HealthEvidence)
	default:
		return false
	}
}

func updateTrainingDeployment(ctx context.Context, q *db.Queries, row db.TrainingDeployment, out TrainingDeployment) error {
	return q.UpdateTrainingDeployment(ctx, db.UpdateTrainingDeploymentParams{
		WorkspaceID: row.WorkspaceID, ProcessID: row.ProcessID, ID: row.ID, State: out.State, Document: trainingJSON(out),
	})
}

func (s *TrainingDeploymentService) Observe(ctx context.Context, ws, process, id, actor pgtype.UUID) (TrainingDeployment, error) {
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingDeployment{}, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: id})
	if err != nil {
		return TrainingDeployment{}, err
	}
	out, err := trainingDeployment(row)
	if err != nil {
		return out, err
	}
	if out.State == "failed" || out.State == "blocked" || out.State == "ready" || s.Connector == nil {
		return out, tx.Commit(ctx)
	}

	callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
	observation, callErr := s.Connector.Observe(callCtx, out.request(), out.ExternalID)
	cancel()
	out.record(observation, callErr)
	if err = updateTrainingDeployment(ctx, q, row, out); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDeploymentService) List(ctx context.Context, ws, process, actor pgtype.UUID) (TrainingDeployments, error) {
	out := TrainingDeployments{WorkspaceID: ws.String(), ProcessID: process.String(), Items: []TrainingDeployment{}}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	release, err := s.Releases.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	rows, err := q.ListTrainingDeployments(ctx, db.ListTrainingDeploymentsParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return out, err
	}
	out.CanObserve = s.Connector != nil
	out.BlockedReason = release.BlockedReason
	if !out.CanObserve && out.BlockedReason == "" {
		out.BlockedReason = "connector_unavailable"
	}
	member, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return out, err
	}
	out.CanSubmit = out.CanObserve && release.State == "approved" && (member.Role == "owner" || member.Role == "admin")
	for _, row := range rows {
		item, err := trainingDeployment(row)
		if err != nil {
			return out, err
		}
		if len(release.Reviews) > 0 && release.Reviews[0].ID == item.ReviewID {
			out.CanSubmit = false
		}
		out.Items = append(out.Items, item)
	}
	return out, tx.Commit(ctx)
}

// TrainingDeploymentStatus is the bounded, read-only status exposed to a linked role.
type TrainingDeploymentStatus struct {
	ID                string     `json:"id"`
	ExternalID        string     `json:"external_id"`
	ModelVersionID    string     `json:"model_version_id"`
	TargetEnvironment string     `json:"target_environment"`
	TargetService     string     `json:"target_service"`
	State             string     `json:"state"`
	BlockedReason     string     `json:"blocked_reason"`
	PlannedCoverage   int        `json:"planned_coverage"`
	ObservedCoverage  *int       `json:"observed_coverage,omitempty"`
	ObservedAt        *time.Time `json:"observed_at,omitempty"`
}

func trainingDeploymentStatuses(ctx context.Context, q *db.Queries, ws pgtype.UUID, processID string) ([]TrainingDeploymentStatus, error) {
	process, err := util.ParseUUID(processID)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListTrainingDeployments(ctx, db.ListTrainingDeploymentsParams{WorkspaceID: ws, ProcessID: process})
	if err != nil {
		return nil, err
	}
	items := make([]TrainingDeploymentStatus, 0, len(rows))
	for _, row := range rows {
		d, err := trainingDeployment(row)
		if err != nil {
			return nil, err
		}
		item := TrainingDeploymentStatus{
			ID: d.ID, ExternalID: d.ExternalID, ModelVersionID: d.Plan.ModelVersionID, TargetEnvironment: d.Plan.Target.Environment,
			TargetService: d.Plan.Target.Service, State: d.State, BlockedReason: d.BlockedReason, PlannedCoverage: d.Coverage,
		}
		if d.Observation != nil {
			item.ObservedCoverage, item.ObservedAt = &d.Observation.Coverage, &d.Observation.ObservedAt
		}
		items = append(items, item)
	}
	return items, nil
}
