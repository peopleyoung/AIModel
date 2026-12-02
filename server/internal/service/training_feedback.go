package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/redact"
)

type TrainingFeedbackMaterial struct {
	ID       string `json:"id"`
	Revision int32  `json:"revision"`
}

type TrainingFeedbackInput struct {
	ClientToken      string                    `json:"client_token"`
	Action           string                    `json:"action"`
	Kind             string                    `json:"kind"`
	Summary          string                    `json:"summary"`
	Material         *TrainingFeedbackMaterial `json:"material"`
	SignalID         string                    `json:"signal_id"`
	Candidate        *TrainingReference        `json:"candidate"`
	ExpectedRevision int32                     `json:"expected_revision"`
	ExpectedDigest   string                    `json:"expected_digest"`
	Confirmed        bool                      `json:"confirmed"`
}

type TrainingFeedbackBasis struct {
	DeploymentID     string `json:"deployment_id"`
	ExternalID       string `json:"external_id"`
	ProcessID        string `json:"process_id"`
	ReleaseID        string `json:"release_id"`
	G5ReviewID       string `json:"g5_review_id"`
	AcceptanceID     string `json:"acceptance_id"`
	AcceptanceDigest string `json:"acceptance_digest"`
	ModelVersionID   string `json:"model_version_id"`
	ModelManifest    string `json:"model_manifest"`
	RunID            string `json:"run_id"`
	DatasetDigest    string `json:"dataset_digest"`
	OntologyVersion  int32  `json:"ontology_version"`
	OntologyDigest   string `json:"ontology_digest"`
	ObjectiveDigest  string `json:"objective_digest"`
}

type trainingFeedbackDocument struct {
	Basis        TrainingFeedbackBasis     `json:"basis"`
	Kind         string                    `json:"kind"`
	Summary      string                    `json:"summary"`
	Material     *TrainingFeedbackMaterial `json:"material"`
	SignalID     string                    `json:"signal_id"`
	SignalKind   string                    `json:"signal_kind"`
	ObservedAt   time.Time                 `json:"observed_at"`
	SampleSHA256 string                    `json:"sample_sha256"`
	Candidate    *TrainingReference        `json:"candidate"`
	Correction   string                    `json:"correction"`
	Review       string                    `json:"review"`
	CorrectedBy  string                    `json:"corrected_by"`
}

type TrainingFeedback struct {
	trainingFeedbackDocument
	ID            string    `json:"id"`
	Revision      int32     `json:"revision"`
	ActorID       string    `json:"actor_id"`
	OperationID   string    `json:"operation_id"`
	AccessScope   string    `json:"access_scope"`
	State         string    `json:"state"`
	ContentDigest string    `json:"content_digest"`
	CreatedAt     time.Time `json:"created_at"`
	CanCorrect    bool      `json:"can_correct"`
	CanReview     bool      `json:"can_review"`
}

type TrainingFeedbackList struct {
	DeploymentID string             `json:"deployment_id"`
	Items        []TrainingFeedback `json:"items"`
	CanRecord    bool               `json:"can_record"`
	CanPropose   bool               `json:"can_propose"`
}

func trainingFeedback(row db.TrainingFeedbackRevision) (TrainingFeedback, error) {
	out := TrainingFeedback{ID: row.FeedbackID.String(), Revision: row.Revision, ActorID: row.ActorID.String(), OperationID: row.OperationID.String(),
		AccessScope: row.AccessScope, State: row.State, ContentDigest: row.ContentDigest, CreatedAt: row.CreatedAt.Time}
	if json.Unmarshal(row.Document, &out.trainingFeedbackDocument) != nil || extractionDigest(out.trainingFeedbackDocument) != row.ContentDigest ||
		out.Basis.ProcessID != row.ProcessID.String() || out.Basis.DeploymentID != row.DeploymentID.String() || out.SampleSHA256 != row.SampleSha256 ||
		(out.Candidate == nil) != !row.CandidateVersionID.Valid || (out.Candidate != nil && out.Candidate.VersionID != row.CandidateVersionID.String()) {
		return out, ErrOntologyExtractionConflict
	}
	return out, nil
}

func feedbackSource(ctx context.Context, q *db.Queries, ws pgtype.UUID, ref TrainingFeedbackMaterial) (OntologySourceMaterialRevision, string, error) {
	var out OntologySourceMaterialRevision
	id, err := util.ParseUUID(ref.ID)
	if err != nil || ref.Revision < 1 {
		return out, "", ErrOntologyExtractionInvalid
	}
	if _, err = q.LockOntologySourceMaterial(ctx, db.LockOntologySourceMaterialParams{WorkspaceID: ws, ID: id}); err != nil {
		return out, "", err
	}
	service := OntologySourceMaterialService{Queries: q}
	current, err := service.Get(ctx, ws, id)
	if err != nil {
		return out, "", err
	}
	out, err = service.GetRevision(ctx, ws, id, ref.Revision)
	if err != nil {
		return out, "", err
	}
	scope := "maintainers"
	if current.AccessScope == "workspace" && out.AccessScope == "workspace" {
		scope = "workspace"
	}
	return out, scope, nil
}

func feedbackVisible(ctx context.Context, q *db.Queries, ws pgtype.UUID, f TrainingFeedback, operator bool) (bool, error) {
	if f.Material == nil {
		return f.AccessScope == "workspace" || operator, nil
	}
	source, scope, err := feedbackSource(ctx, q, ws, *f.Material)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return source.SHA256 == f.SampleSHA256 && ((scope == "workspace" && f.AccessScope == "workspace") || operator), nil
}

func trainingFeedbackWriteAccess(f *TrainingFeedback, actor pgtype.UUID, operator bool) {
	f.CanCorrect = (operator || f.ActorID == actor.String()) && f.State == "recorded"
	f.CanReview = operator && f.State == "corrected" && f.CorrectedBy != actor.String()
}

func (s *TrainingDeploymentService) ListFeedback(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID) (TrainingFeedbackList, error) {
	out := TrainingFeedbackList{DeploymentID: deployment.String(), Items: []TrainingFeedback{}}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	d, err := s.rollbackDeployment(ctx, q, ws, process, deployment)
	if err != nil {
		return out, err
	}
	access := requireTrainingDeploymentOperator(ctx, q, ws, actor)
	if access != nil && !errors.Is(access, ErrStageReviewForbidden) {
		return out, access
	}
	operator := access == nil
	out.CanRecord = d.State == "ready"
	var rows []db.TrainingFeedbackRevision
	if id.Valid {
		rows, err = q.ListTrainingFeedbackHistory(ctx, db.ListTrainingFeedbackHistoryParams{WorkspaceID: ws, ProcessID: process,
			DeploymentID: deployment, FeedbackID: id, IncludeRestricted: operator})
	} else {
		rows, err = q.ListTrainingFeedback(ctx, db.ListTrainingFeedbackParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment, IncludeRestricted: operator})
	}
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		f, err := trainingFeedback(row)
		if err != nil {
			return out, err
		}
		visible, err := feedbackVisible(ctx, q, ws, f, operator)
		if err != nil {
			return out, err
		}
		if visible {
			if !id.Valid {
				trainingFeedbackWriteAccess(&f, actor, operator)
			}
			out.Items = append(out.Items, f)
		}
	}
	if !id.Valid && slices.ContainsFunc(out.Items, func(f TrainingFeedback) bool { return f.State == "reviewed" && f.AccessScope == "workspace" }) {
		datasets := s.Releases.Datasets
		p, err := datasets.Processes.view(ctx, q, ws, process, actor)
		if err != nil {
			return out, err
		}
		out.CanPropose, err = datasets.canProposeIteration(ctx, q, ws, actor, p)
		if err != nil {
			return out, err
		}
	}
	if id.Valid && len(out.Items) == 0 {
		return out, pgx.ErrNoRows
	}
	return out, tx.Commit(ctx)
}

func feedbackAcceptance(ctx context.Context, q *db.Queries, ws pgtype.UUID, d TrainingDeployment) (TrainingAcceptanceEvidence, error) {
	var evidence TrainingAcceptanceEvidence
	id, err := util.ParseUUID(d.Plan.AcceptanceReviewID)
	if err != nil {
		return evidence, err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return evidence, err
	}
	if row.Checkpoint != "G4" || row.SubjectType != "training_candidate" || row.SubjectID.String() != d.Plan.RunID ||
		row.ContentDigest != d.Plan.AcceptanceDigest || json.Unmarshal(row.Document, &evidence) != nil ||
		extractionDigest(evidence) != row.ContentDigest || evidence.ModelVersionID != d.Plan.ModelVersionID ||
		evidence.ManifestDigest != d.Plan.ModelManifest || evidence.Run.ProcessID != d.Plan.ProcessID ||
		evidence.ObjectiveDigest != d.Plan.ObjectiveDigest {
		return evidence, ErrOntologyExtractionConflict
	}
	return evidence, nil
}

func newTrainingFeedback(ctx context.Context, q *db.Queries, ws, deployment pgtype.UUID, d TrainingDeployment, operator bool, in TrainingFeedbackInput) (TrainingFeedback, error) {
	var out TrainingFeedback
	if d.State != "ready" || d.Observation == nil {
		return out, ErrOntologyExtractionConflict
	}
	evidence, err := feedbackAcceptance(ctx, q, ws, d)
	if err != nil {
		return out, err
	}
	out = TrainingFeedback{ID: newReviewUUID().String(), State: "recorded", Revision: 1, AccessScope: "workspace"}
	out.Kind, out.Summary, out.ObservedAt = in.Kind, in.Summary, time.Now().UTC()
	out.Basis = TrainingFeedbackBasis{DeploymentID: d.ID, ExternalID: d.ExternalID, ProcessID: d.Plan.ProcessID, ReleaseID: d.Plan.ID,
		G5ReviewID: d.ReviewID, AcceptanceID: d.Plan.AcceptanceReviewID, AcceptanceDigest: d.Plan.AcceptanceDigest, ModelVersionID: d.Plan.ModelVersionID,
		ModelManifest: d.Plan.ModelManifest, RunID: d.Plan.RunID, DatasetDigest: evidence.DatasetDigest, OntologyVersion: d.Plan.OntologyVersion,
		OntologyDigest: d.Plan.OntologyDigest, ObjectiveDigest: d.Plan.ObjectiveDigest}
	switch in.Kind {
	case "opinion":
		if in.Material != nil || in.SignalID != "" {
			return out, ErrOntologyExtractionInvalid
		}
	case "sample":
		if in.Material == nil || in.SignalID != "" {
			return out, ErrOntologyExtractionInvalid
		}
		source, scope, err := feedbackSource(ctx, q, ws, *in.Material)
		if err != nil {
			return out, err
		}
		if scope != "workspace" && !operator {
			return out, pgx.ErrNoRows
		}
		testID, err := util.ParseUUID(evidence.Evaluation.Dataset.VersionID)
		if err != nil {
			return out, err
		}
		testAsset, err := q.GetTrainingVersionAsset(ctx, db.GetTrainingVersionAssetParams{WorkspaceID: ws, ID: testID})
		if err != nil {
			return out, err
		}
		files, err := q.ListAssetFiles(ctx, db.ListAssetFilesParams{WorkspaceID: ws, AssetID: testAsset, VersionID: testID, PageLimit: 1002})
		if err != nil {
			return out, err
		}
		if slices.ContainsFunc(files, func(f db.AssetFile) bool { return f.Sha256.String == source.SHA256 }) {
			return out, ErrOntologyExtractionConflict
		}
		out.Material, out.SampleSHA256, out.AccessScope = in.Material, source.SHA256, scope
	case "signal", "verified_fact":
		if !releaseReference.MatchString(in.SignalID) || in.Material != nil {
			return out, ErrOntologyExtractionInvalid
		}
		row, err := q.GetTrainingMonitorSignal(ctx, db.GetTrainingMonitorSignalParams{WorkspaceID: ws, DeploymentID: deployment, SignalID: in.SignalID})
		if err != nil {
			return out, err
		}
		var signal TrainingMonitorEvent
		if json.Unmarshal(row.Document, &signal) != nil || signal.ModelVersionID != d.Plan.ModelVersionID ||
			signal.ExternalID != d.ExternalID || signal.ID != in.SignalID {
			return out, ErrOntologyExtractionConflict
		}
		if in.Kind == "verified_fact" && (signal.Kind == "drift" || signal.Disposition == "historical" || signal.Disposition == "unconfigured") {
			return out, ErrOntologyExtractionConflict
		}
		out.SignalID, out.SignalKind, out.ObservedAt = signal.ID, signal.Kind, signal.ObservedAt
	default:
		return out, ErrOntologyExtractionInvalid
	}
	return out, nil
}

func (s *TrainingDeploymentService) WriteFeedback(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID, in TrainingFeedbackInput) (TrainingFeedback, error) {
	var out TrainingFeedback
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || !boundedEvaluationText(in.Summary, 4000) || redact.Text(in.Summary) != in.Summary ||
		in.ExpectedRevision < 0 || !slices.Contains([]string{"record", "correct", "review"}, in.Action) ||
		(in.Action == "record") == id.Valid || (in.Action == "record" && (in.ExpectedRevision != 0 || in.ExpectedDigest != "" || in.Candidate != nil)) ||
		(in.Action != "record" && (!assetSHA.MatchString(in.ExpectedDigest) || in.Material != nil || in.SignalID != "" || in.Kind != "")) ||
		(in.Action == "review" && (!in.Confirmed || in.Candidate != nil)) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Releases.Datasets.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	d, err := s.rollbackDeployment(ctx, q, ws, process, deployment)
	if err != nil {
		return out, err
	}
	access := requireTrainingDeploymentOperator(ctx, q, ws, actor)
	if access != nil && !errors.Is(access, ErrStageReviewForbidden) {
		return out, access
	}
	operator := access == nil
	inputDigest := extractionDigest([]any{deployment.String(), id.String(), in})
	prior, err := q.FindTrainingFeedbackOperation(ctx, db.FindTrainingFeedbackOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if prior.ActorID != actor || prior.InputDigest != inputDigest {
			return out, ErrOntologyExtractionConflict
		}
		out, err = trainingFeedback(prior)
		if err != nil {
			return out, err
		}
		visible, err := feedbackVisible(ctx, q, ws, out, operator)
		if err != nil {
			return out, err
		}
		if !visible {
			return out, pgx.ErrNoRows
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if !id.Valid {
		out, err = newTrainingFeedback(ctx, q, ws, deployment, d, operator, in)
		if err != nil {
			return out, err
		}
		id, _ = util.ParseUUID(out.ID)
	} else {
		row, err := q.GetLatestTrainingFeedback(ctx, db.GetLatestTrainingFeedbackParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment, FeedbackID: id})
		if err != nil {
			return out, err
		}
		out, err = trainingFeedback(row)
		if err != nil {
			return out, err
		}
		visible, err := feedbackVisible(ctx, q, ws, out, operator)
		if err != nil {
			return out, err
		}
		if !visible {
			return out, pgx.ErrNoRows
		}
		if out.Revision != in.ExpectedRevision || out.ContentDigest != in.ExpectedDigest {
			return out, ErrOntologyExtractionConflict
		}
		trainingFeedbackWriteAccess(&out, actor, operator)
		if (in.Action == "correct" && !out.CanCorrect) || (in.Action == "review" && !out.CanReview) {
			return out, ErrStageReviewForbidden
		}
		out.Revision++
		if in.Action == "correct" {
			if (out.Kind == "sample" && out.AccessScope == "workspace") != (in.Candidate != nil) {
				return out, ErrOntologyExtractionInvalid
			}
			out.State, out.Candidate, out.Correction, out.CorrectedBy = "corrected", in.Candidate, in.Summary, actor.String()
		} else {
			out.State, out.Review = "reviewed", in.Summary
		}
		if out.Candidate != nil {
			_, scope, err := feedbackSource(ctx, q, ws, *out.Material)
			if err != nil {
				return out, err
			}
			if scope != "workspace" {
				return out, ErrOntologyExtractionConflict
			}
			if err = s.Releases.Datasets.checkFeedbackCandidate(ctx, q, ws, out); err != nil {
				return out, err
			}
		}
	}
	var candidate pgtype.UUID
	if out.Candidate != nil {
		candidate, _ = util.ParseUUID(out.Candidate.VersionID)
	}
	row, err := q.SaveTrainingFeedbackRevision(ctx, db.SaveTrainingFeedbackRevisionParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment,
		FeedbackID: id, Revision: out.Revision, OperationID: op, ActorID: actor, AccessScope: out.AccessScope, State: out.State, SampleSha256: out.SampleSHA256,
		CandidateVersionID: candidate, InputDigest: inputDigest, ContentDigest: extractionDigest(out.trainingFeedbackDocument), Document: trainingJSON(out.trainingFeedbackDocument)})
	if err != nil {
		return out, err
	}
	out, err = trainingFeedback(row)
	if err != nil {
		return out, err
	}
	trainingFeedbackWriteAccess(&out, actor, operator)
	return out, tx.Commit(ctx)
}

func checkFeedbackDataset(ctx context.Context, q *db.Queries, ws, id pgtype.UUID, item DatasetInventory, add func(string, string, string)) error {
	paths := make(map[string]string, len(item.Files))
	for _, file := range item.Files {
		paths[file.RelativePath] = file.SHA256
	}
	var train, heldOut []string
	for _, sample := range item.Manifest.Samples {
		hash := paths[sample.Path]
		if hash == "" {
			continue
		}
		if item.Role == "dataset" && sample.Split == "train" {
			train = append(train, hash)
		} else {
			heldOut = append(heldOut, hash)
		}
	}
	if len(train) > 0 {
		hashes, err := q.TrainingFeedbackUnreviewedHashes(ctx, db.TrainingFeedbackUnreviewedHashesParams{WorkspaceID: ws, CandidateVersionID: id, Hashes: train})
		if err != nil {
			return err
		}
		if len(hashes) > 0 {
			add("feedback_review_required", item.Role, "")
		}
	}
	if len(heldOut) > 0 {
		hashes, err := q.TrainingFeedbackSampleHashes(ctx, db.TrainingFeedbackSampleHashesParams{WorkspaceID: ws, Hashes: heldOut})
		if err != nil {
			return err
		}
		if len(hashes) > 0 {
			add("feedback_in_fixed_test", item.Role, "")
		}
	}
	return nil
}

func (s *TrainingDatasetService) checkFeedbackCandidate(ctx context.Context, q *db.Queries, ws pgtype.UUID, f TrainingFeedback) error {
	id, err := util.ParseUUID(f.Candidate.VersionID)
	if err != nil || !assetSHA.MatchString(f.Candidate.ManifestDigest) {
		return ErrOntologyExtractionInvalid
	}
	asset, err := q.GetTrainingVersionAsset(ctx, db.GetTrainingVersionAssetParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return err
	}
	version, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset, ID: id})
	if err != nil {
		return err
	}
	if !version.CreatedAt.Time.After(f.ObservedAt) {
		return ErrOntologyExtractionConflict
	}
	items, issues, err := s.capture(ctx, q, ws, TrainingDatasetInput{Dataset: *f.Candidate,
		Delivery: DatasetDelivery{Revision: f.Candidate.VersionID, Evidence: f.ID, LatestConfirmed: true}})
	if err != nil {
		return err
	}
	for _, issue := range issues {
		if issue.Code != "feedback_review_required" {
			return ErrOntologyExtractionConflict
		}
	}
	if len(items) != 1 || items[0].Manifest == nil {
		return ErrOntologyExtractionConflict
	}
	for _, file := range items[0].Files {
		if file.SHA256 != f.SampleSHA256 {
			continue
		}
		for _, sample := range items[0].Manifest.Samples {
			if sample.Path == file.RelativePath && sample.Split == "train" && (sample.State == "reviewed" || sample.State == "negative") {
				return nil
			}
		}
	}
	return ErrOntologyExtractionConflict
}

type TrainingFeedbackIterationInput struct {
	ClientToken    string             `json:"client_token"`
	ExpectedDigest string             `json:"expected_digest"`
	Name           string             `json:"name"`
	Rationale      string             `json:"rationale"`
	Areas          []string           `json:"areas"`
	Objective      *TrainingObjective `json:"objective"`
}

type TrainingIterationFeedback struct {
	ID           string             `json:"id"`
	DeploymentID string             `json:"deployment_id"`
	Digest       string             `json:"digest"`
	Candidate    *TrainingReference `json:"candidate,omitempty"`
}

func (s *TrainingDatasetService) feedbackIterationSource(ctx context.Context, q *db.Queries, ws, process, actor pgtype.UUID, ref TrainingIterationFeedback) (TrainingFeedback, trainingEvaluationBasis, TrainingAcceptanceReview, error) {
	var basis trainingEvaluationBasis
	var accepted TrainingAcceptanceReview
	id, err := util.ParseUUID(ref.ID)
	deployment, deploymentErr := util.ParseUUID(ref.DeploymentID)
	if err != nil || deploymentErr != nil {
		return TrainingFeedback{}, basis, accepted, ErrOntologyExtractionInvalid
	}
	row, err := q.GetLatestTrainingFeedback(ctx, db.GetLatestTrainingFeedbackParams{WorkspaceID: ws, ProcessID: process, DeploymentID: deployment, FeedbackID: id})
	if err != nil {
		return TrainingFeedback{}, basis, accepted, err
	}
	f, err := trainingFeedback(row)
	if err != nil {
		return f, basis, accepted, err
	}
	visible, err := feedbackVisible(ctx, q, ws, f, false)
	if err != nil {
		return f, basis, accepted, err
	}
	if !visible || f.State != "reviewed" || f.ContentDigest != ref.Digest {
		return f, basis, accepted, ErrOntologyExtractionConflict
	}
	if f.Candidate != nil {
		if err = s.checkFeedbackCandidate(ctx, q, ws, f); err != nil {
			return f, basis, accepted, err
		}
	}
	run, runErr := util.ParseUUID(f.Basis.RunID)
	review, reviewErr := util.ParseUUID(f.Basis.AcceptanceID)
	if runErr != nil || reviewErr != nil {
		return f, basis, accepted, ErrOntologyExtractionConflict
	}
	gates := TrainingReleaseService{Datasets: s}
	accepted, err = gates.accepted(ctx, q, ws, process, run, review, actor)
	if err != nil {
		return f, basis, accepted, err
	}
	if accepted.ContentDigest != f.Basis.AcceptanceDigest || accepted.Evidence.ModelVersionID != f.Basis.ModelVersionID {
		return f, basis, accepted, ErrOntologyExtractionConflict
	}
	target, err := s.acceptanceTarget(ctx, q, ws, process, run, actor)
	return f, target.basis, accepted, err
}

func (s *TrainingDatasetService) ProposeFeedbackIteration(ctx context.Context, ws, process, deployment, id, actor pgtype.UUID, in TrainingFeedbackIterationInput) (TrainingIteration, error) {
	var out TrainingIteration
	op, err := util.ParseUUID(in.ClientToken)
	if err != nil || !assetSHA.MatchString(in.ExpectedDigest) ||
		!validIterationDirection(in.Name, in.Rationale, in.Areas, in.Objective) {
		return out, ErrOntologyExtractionInvalid
	}
	fields := []string{in.Name, in.Rationale}
	if in.Objective != nil {
		fields = append(fields, in.Objective.Goal, in.Objective.Scope, in.Objective.SuccessCriteria, in.Objective.EvaluationProtocol)
	}
	if slices.ContainsFunc(fields, func(text string) bool { return redact.Text(text) != text }) {
		return out, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	allowed, err := s.canProposeIteration(ctx, q, ws, actor, p)
	if err != nil {
		return out, err
	}
	if !allowed {
		return out, ErrStageReviewForbidden
	}
	requestDigest := extractionDigest([]any{process.String(), deployment.String(), id.String(), in})
	prior, err := q.GetTrainingIterationOperation(ctx, db.GetTrainingIterationOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		if prior.RequestedBy != actor || prior.RequestDigest != requestDigest {
			return out, ErrOntologyExtractionConflict
		}
		out, err = trainingIterationFromRow(prior)
		if err != nil {
			return out, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	_, err = q.GetConfirmedTrainingIteration(ctx, db.GetConfirmedTrainingIterationParams{WorkspaceID: ws, ProcessID: process})
	if !errors.Is(err, pgx.ErrNoRows) {
		if err == nil {
			err = ErrOntologyExtractionConflict
		}
		return out, err
	}

	ref := TrainingIterationFeedback{ID: id.String(), DeploymentID: deployment.String(), Digest: in.ExpectedDigest}
	f, basis, source, err := s.feedbackIterationSource(ctx, q, ws, process, actor, ref)
	if err != nil {
		return out, err
	}
	ref.Candidate = f.Candidate
	if ref.Candidate != nil && !slices.Contains(in.Areas, "data") {
		return out, ErrOntologyExtractionInvalid
	}
	test := basis.test
	pinned := TrainingTestBasis{AssetID: test.AssetID, Dataset: TrainingReference{test.VersionID, test.ManifestDigest}, Split: basis.split, Protocol: source.Evidence.Objective.EvaluationProtocol}
	proposal := trainingIterationProposal{
		ReviewID: source.ID, EvidenceDigest: source.ContentDigest, ReturnEvent: source.Events[len(source.Events)-1], Evidence: source.Evidence,
		Name: in.Name, Areas: in.Areas, Rationale: in.Rationale, Objective: source.Evidence.Objective, Feedback: &ref,
		OriginalTest: pinned, TestBasis: pinned, TestSeparate: basis.spec.Evaluation != nil, TestSplitDigest: iterationSplitDigest(*test, pinned.Split),
	}
	if in.Objective != nil {
		proposal.Objective = *in.Objective
	}
	if proposal.Objective.EvaluationProtocol != pinned.Protocol {
		return out, ErrOntologyExtractionConflict
	}
	if ref.Candidate != nil {
		in := TrainingDatasetInput{Dataset: *ref.Candidate, Evaluation: basis.spec.Evaluation, Delivery: DatasetDelivery{
			Revision: ref.Candidate.VersionID, Evidence: ref.ID, LatestConfirmed: true,
		}}
		items, issues, err := s.capture(ctx, q, ws, in)
		if err != nil {
			return out, err
		}
		if len(issues) > 0 || !(TrainingIteration{trainingIterationProposal: proposal}).allowsDataset(in, items) {
			return out, ErrOntologyExtractionConflict
		}
	}
	row, err := q.CreateTrainingIteration(ctx, db.CreateTrainingIterationParams{
		WorkspaceID: ws, ProcessID: process, ID: newReviewUUID(), RequestedBy: actor, OperationID: op,
		RequestDigest: requestDigest, ProposalDigest: extractionDigest(proposal), Document: trainingJSON(proposal),
	})
	if err != nil {
		return out, err
	}
	out, err = trainingIterationFromRow(row)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
