package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const trainingMonitorWindow = 10 * time.Minute

// ReadTrainingSignals returns normalized scores and workspace-visible evidence
// references for the exact verified deployment. It returns no raw samples,
// source URLs, credentials, or operator-controlled expressions.
type TrainingMonitoringConnector interface {
	ReadTrainingSignals(context.Context, TrainingDeploymentObservation) ([]TrainingMonitorSignal, error)
}

type TrainingMonitorThreshold struct {
	Alert   float64 `json:"alert"`
	Recover float64 `json:"recover"`
}

type TrainingMonitorInput struct {
	ExpectedRevision int32                               `json:"expected_revision"`
	Rules            map[string]TrainingMonitorThreshold `json:"rules"`
}

type TrainingMonitorSignal struct {
	ID                string    `json:"id"`
	Kind              string    `json:"kind"`
	Value             float64   `json:"value"`
	DeploymentID      string    `json:"deployment_id"`
	ExternalID        string    `json:"external_id"`
	ModelVersionID    string    `json:"model_version_id"`
	WorkspaceID       string    `json:"workspace_id"`
	TargetEnvironment string    `json:"target_environment"`
	TargetService     string    `json:"target_service"`
	ObservedAt        time.Time `json:"observed_at"`
	Evidence          string    `json:"evidence"`
}

type TrainingMonitorEvent struct {
	TrainingMonitorSignal
	PolicyRevision int32  `json:"policy_revision"`
	Disposition    string `json:"disposition"`
	PauseID        string `json:"pause_id"`
}

type TrainingMonitoring struct {
	DeploymentID string                              `json:"deployment_id"`
	State        string                              `json:"state"`
	Revision     int32                               `json:"revision"`
	ConfiguredBy string                              `json:"configured_by"`
	Rules        map[string]TrainingMonitorThreshold `json:"rules"`
	Events       []TrainingMonitorEvent              `json:"events"`
	CanConfigure bool                                `json:"can_configure"`
	CanPoll      bool                                `json:"can_poll"`
}

var trainingMonitorKinds = []string{"health", "resources", "drift", "quality"}

func monitorValue(v float64) bool {
	return !math.IsNaN(v) && v >= 0 && v <= 100
}

func monitorHighIsBad(kind string) bool {
	return kind == "resources" || kind == "drift"
}

func validateMonitorRules(rules map[string]TrainingMonitorThreshold) bool {
	if len(rules) == 0 || len(rules) > len(trainingMonitorKinds) {
		return false
	}
	for kind, rule := range rules {
		if !slices.Contains(trainingMonitorKinds, kind) || !monitorValue(rule.Alert) || !monitorValue(rule.Recover) {
			return false
		}
		if (monitorHighIsBad(kind) && rule.Recover >= rule.Alert) || (!monitorHighIsBad(kind) && rule.Recover <= rule.Alert) {
			return false
		}
	}
	return true
}

func monitorPolicyMatches(p db.TrainingMonitorPolicy, target TrainingReleaseTarget) bool {
	return p.ConnectorVersion == target.ConnectorVersion && p.TargetPolicyDigest == target.PolicyDigest
}

func (s *TrainingDeploymentService) Monitoring(ctx context.Context, ws, process, id, actor pgtype.UUID, in *TrainingMonitorInput) (TrainingMonitoring, error) {
	out := TrainingMonitoring{DeploymentID: id.String(), State: "policy_required",
		Rules: map[string]TrainingMonitorThreshold{}, Events: []TrainingMonitorEvent{}}
	if in != nil && (in.ExpectedRevision < 0 || !validateMonitorRules(in.Rules)) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	row, err := q.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: id})
	if err != nil {
		return out, err
	}
	deployment, err := trainingDeployment(row)
	if err != nil {
		return out, err
	}
	target := deployment.Plan.Target
	latest, err := q.GetLastReadyTrainingTargetDeployment(ctx, db.GetLastReadyTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: target.Environment, TargetService: target.Service,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	operatorErr := requireTrainingDeploymentOperator(ctx, q, ws, actor)
	if operatorErr != nil && !errors.Is(operatorErr, ErrStageReviewForbidden) {
		return out, operatorErr
	}
	out.CanConfigure = operatorErr == nil && latest.ID == id
	policy, err := q.GetTrainingMonitorPolicy(ctx, db.GetTrainingMonitorPolicyParams{
		WorkspaceID: ws, TargetEnvironment: target.Environment, TargetService: target.Service,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if in != nil {
		if !out.CanConfigure {
			return out, ErrStageReviewForbidden
		}
		if policy.Revision != in.ExpectedRevision {
			return out, ErrOntologyExtractionConflict
		}
		policy, err = q.SetTrainingMonitorPolicy(ctx, db.SetTrainingMonitorPolicyParams{
			WorkspaceID: ws, TargetEnvironment: target.Environment, TargetService: target.Service,
			ConnectorVersion: target.ConnectorVersion, TargetPolicyDigest: target.PolicyDigest, ConfiguredBy: actor,
			Rules: trainingJSON(in.Rules),
		})
		if err != nil {
			return out, err
		}
	}
	out.Revision = policy.Revision
	if monitorPolicyMatches(policy, *target) {
		if err := json.Unmarshal(policy.Rules, &out.Rules); err != nil {
			return out, err
		}
		out.ConfiguredBy = policy.ConfiguredBy.String()
		out.State = "enabled"
	}
	if _, ok := s.Connector.(TrainingMonitoringConnector); !ok {
		out.State = "connector_unavailable"
	} else if latest.ID != id {
		out.State = "historical_deployment"
	}
	out.CanPoll = out.State == "enabled" && operatorErr == nil
	history, err := q.ListTrainingMonitorSignals(ctx, db.ListTrainingMonitorSignalsParams{WorkspaceID: ws, DeploymentID: id})
	if err != nil {
		return out, err
	}
	for _, row := range history {
		var event TrainingMonitorEvent
		if err := json.Unmarshal(row.Document, &event); err != nil {
			return out, err
		}
		out.Events = append(out.Events, event)
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDeploymentService) PollMonitoring(ctx context.Context, ws, process, id, actor pgtype.UUID) (TrainingMonitoring, error) {
	out, err := s.Monitoring(ctx, ws, process, id, actor, nil)
	if err != nil {
		return out, err
	}
	if !out.CanPoll {
		return out, ErrStageReviewForbidden
	}
	row, err := s.Releases.Datasets.Processes.Queries.GetTrainingDeployment(ctx, db.GetTrainingDeploymentParams{WorkspaceID: ws, ProcessID: process, ID: id})
	if err != nil {
		return out, err
	}
	if err = s.collectTrainingSignals(ctx, ws, id, row.TargetEnvironment, row.TargetService); err != nil {
		return out, err
	}
	return s.Monitoring(ctx, ws, process, id, actor, nil)
}

func (s *TrainingDeploymentService) RunMonitoring(ctx context.Context) {
	if _, ok := s.Connector.(TrainingMonitoringConnector); !ok {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		queries := s.Releases.Datasets.Processes.Queries
		targets, err := queries.ListMonitoredTrainingTargets(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("list training monitoring targets", "error", err)
		}
		for _, target := range targets {
			if ctx.Err() != nil {
				return
			}
			if err := s.collectTrainingSignals(ctx, target.WorkspaceID, pgtype.UUID{}, target.TargetEnvironment, target.TargetService); err != nil {
				slog.Warn("collect training monitor signals", "workspace_id", target.WorkspaceID, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *TrainingDeploymentService) collectTrainingSignals(ctx context.Context, ws, requested pgtype.UUID, environment, target string) error {
	connector, ok := s.Connector.(TrainingMonitoringConnector)
	if !ok {
		return ErrOntologyExtractionConflict
	}
	processes := s.Releases.Datasets.Processes
	row, err := processes.Queries.GetLastReadyTrainingTargetDeployment(ctx, db.GetLastReadyTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: environment, TargetService: target,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && requested.Valid && requested != row.ID) {
		return nil
	}
	if err != nil {
		return err
	}
	deployment, err := trainingDeployment(row)
	if err != nil {
		return err
	}
	if deployment.Observation == nil {
		return ErrOntologyExtractionConflict
	}
	callCtx, cancel := context.WithTimeout(ctx, deploymentCallTimeout)
	signals, err := connector.ReadTrainingSignals(callCtx, *deployment.Observation)
	cancel()
	if err != nil {
		return errors.New("training monitoring connector unavailable")
	}
	if len(signals) > 100 {
		return ErrOntologyExtractionInvalid
	}
	if len(signals) == 0 {
		return nil
	}
	// The freshest sample takes precedence even when a provider returns a
	// backlog in arrival order. Retain all older observations in history.
	slices.SortFunc(signals, func(a, b TrainingMonitorSignal) int {
		if order := b.ObservedAt.Compare(a.ObservedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	tx, err := processes.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := processes.Queries.WithTx(tx)
	if _, err = q.LockStageReviewWorkspace(ctx, ws); err != nil {
		return err
	}
	current, err := q.GetLastReadyTrainingTargetDeployment(ctx, db.GetLastReadyTrainingTargetDeploymentParams{
		WorkspaceID: ws, TargetEnvironment: environment, TargetService: target,
	})
	if err != nil {
		return err
	}
	policy, err := q.GetTrainingMonitorPolicy(ctx, db.GetTrainingMonitorPolicyParams{WorkspaceID: ws, TargetEnvironment: environment, TargetService: target})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !monitorPolicyMatches(policy, *deployment.Plan.Target)) {
		return nil
	}
	if err != nil {
		return err
	}
	var rules map[string]TrainingMonitorThreshold
	if json.Unmarshal(policy.Rules, &rules) != nil || !validateMonitorRules(rules) {
		return ErrOntologyExtractionConflict
	}
	for _, signal := range signals {
		if err = saveTrainingMonitorSignal(ctx, q, row, deployment, policy.Revision, rules, signal, current.ID == row.ID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func saveTrainingMonitorSignal(ctx context.Context, q *db.Queries, row db.TrainingDeployment, deployment TrainingDeployment, revision int32,
	rules map[string]TrainingMonitorThreshold, signal TrainingMonitorSignal, active bool) error {
	signal.ObservedAt = signal.ObservedAt.UTC().Truncate(time.Microsecond)
	now := time.Now()
	if !releaseReference.MatchString(signal.ID) || !releaseReference.MatchString(signal.Evidence) || !monitorValue(signal.Value) ||
		!slices.Contains(trainingMonitorKinds, signal.Kind) || signal.DeploymentID != deployment.ID || signal.ExternalID != deployment.ExternalID ||
		signal.ModelVersionID != deployment.Plan.ModelVersionID || signal.WorkspaceID != row.WorkspaceID.String() ||
		signal.TargetEnvironment != row.TargetEnvironment || signal.TargetService != row.TargetService ||
		signal.ObservedAt.Before(deployment.CreatedAt) || signal.ObservedAt.After(now.Add(time.Minute)) {
		return ErrOntologyExtractionInvalid
	}
	key := db.GetTrainingMonitorSignalParams{WorkspaceID: row.WorkspaceID, DeploymentID: row.ID, SignalID: signal.ID}
	prior, err := q.GetTrainingMonitorSignal(ctx, key)
	if err == nil {
		var event TrainingMonitorEvent
		if json.Unmarshal(prior.Document, &event) != nil || event.TrainingMonitorSignal != signal {
			return ErrOntologyExtractionConflict
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	last, err := q.GetLatestTrainingMonitorSignal(ctx, db.GetLatestTrainingMonitorSignalParams{
		WorkspaceID: row.WorkspaceID, DeploymentID: row.ID, Kind: signal.Kind,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rule, configured := rules[signal.Kind]
	event := TrainingMonitorEvent{TrainingMonitorSignal: signal, PolicyRevision: revision, Disposition: "normal"}
	switch {
	case !active || now.Sub(signal.ObservedAt) > trainingMonitorWindow || (last.ObservedAt.Valid && !signal.ObservedAt.After(last.ObservedAt.Time)):
		event.Disposition = "historical"
	case !configured:
		event.Disposition = "unconfigured"
	case (monitorHighIsBad(signal.Kind) && signal.Value >= rule.Alert) || (!monitorHighIsBad(signal.Kind) && signal.Value <= rule.Alert):
		event.Disposition = "alert"
		pause, err := activeReleasePause(ctx, q, row.WorkspaceID, *deployment.Plan.Target)
		if err != nil {
			return err
		}
		if pause == nil {
			p, err := q.SaveTrainingReleasePause(ctx, db.SaveTrainingReleasePauseParams{WorkspaceID: row.WorkspaceID, ID: newReviewUUID(),
				DeploymentID: row.ID, TargetEnvironment: row.TargetEnvironment, TargetService: row.TargetService, Source: "monitoring", Reason: signal.Kind})
			if err != nil {
				return err
			}
			event.PauseID = p.ID.String()
		} else {
			event.PauseID = pause.ID
		}
	case (monitorHighIsBad(signal.Kind) && signal.Value <= rule.Recover) || (!monitorHighIsBad(signal.Kind) && signal.Value >= rule.Recover):
		event.Disposition = "recovery_observed"
	}
	return q.SaveTrainingMonitorSignal(ctx, db.SaveTrainingMonitorSignalParams{WorkspaceID: row.WorkspaceID, DeploymentID: row.ID, SignalID: signal.ID,
		Kind: signal.Kind, ObservedAt: pgtype.Timestamptz{Time: signal.ObservedAt, Valid: true}, Document: trainingJSON(event)})
}
