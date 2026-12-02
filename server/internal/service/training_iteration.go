package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type TrainingTestRevision struct {
	Dataset TrainingReference `json:"dataset"`
	Split   string            `json:"split"`
	Source  string            `json:"source"`
}

type TrainingIterationInput struct {
	ClientToken    string                `json:"client_token"`
	ReturnEvent    int32                 `json:"return_event"`
	EvidenceDigest string                `json:"evidence_digest"`
	Name           string                `json:"name"`
	Areas          []string              `json:"areas"`
	Rationale      string                `json:"rationale"`
	Objective      *TrainingObjective    `json:"objective,omitempty"`
	TestRevision   *TrainingTestRevision `json:"test_revision,omitempty"`
}

type TrainingIterationConfirmation struct {
	ClientToken    string `json:"client_token"`
	ProposalDigest string `json:"proposal_digest"`
	Confirmed      bool   `json:"confirmed"`
}

type trainingIterationProposal struct {
	ReviewID        string                     `json:"review_id"`
	EvidenceDigest  string                     `json:"evidence_digest"`
	ReturnEvent     StageReviewEvent           `json:"return_event"`
	Evidence        TrainingAcceptanceEvidence `json:"evidence"`
	Name            string                     `json:"name"`
	Areas           []string                   `json:"areas"`
	Rationale       string                     `json:"rationale"`
	Objective       TrainingObjective          `json:"objective"`
	OriginalTest    TrainingTestBasis          `json:"original_test"`
	TestBasis       TrainingTestBasis          `json:"test_basis"`
	TestSeparate    bool                       `json:"test_separate"`
	TestRevised     bool                       `json:"test_revised"`
	TestSource      string                     `json:"test_source,omitempty"`
	TestSplitDigest string                     `json:"test_split_digest"`
	Feedback        *TrainingIterationFeedback `json:"feedback,omitempty"`
}

type TrainingIteration struct {
	trainingIterationProposal
	ID             string     `json:"id"`
	ProcessID      string     `json:"process_id"`
	RequestedBy    string     `json:"requested_by"`
	ProposalDigest string     `json:"proposal_digest"`
	CreatedAt      time.Time  `json:"created_at"`
	SuccessorID    *string    `json:"successor_id"`
	ConfirmedBy    string     `json:"confirmed_by,omitempty"`
	ConfirmedAt    *time.Time `json:"confirmed_at,omitempty"`
}

type TrainingIterationHistory struct {
	WorkspaceID string              `json:"workspace_id"`
	ProcessID   string              `json:"process_id"`
	Incoming    *TrainingIteration  `json:"incoming"`
	Confirmed   *TrainingIteration  `json:"confirmed"`
	Items       []TrainingIteration `json:"items"`
	NextBefore  string              `json:"next_before"`
	CanConfirm  bool                `json:"can_confirm"`
}

func trainingIterationFromRow(row db.TrainingIteration) (TrainingIteration, error) {
	out := TrainingIteration{
		ID: row.ID.String(), ProcessID: row.ProcessID.String(), RequestedBy: row.RequestedBy.String(),
		ProposalDigest: row.ProposalDigest, CreatedAt: row.CreatedAt.Time,
	}
	if json.Unmarshal(row.Document, &out.trainingIterationProposal) != nil ||
		extractionDigest(out.trainingIterationProposal) != row.ProposalDigest || out.Evidence.Run.ProcessID != out.ProcessID {
		return out, ErrOntologyExtractionConflict
	}
	if row.SuccessorID.Valid {
		id := row.SuccessorID.String()
		out.SuccessorID, out.ConfirmedBy, out.ConfirmedAt = &id, row.ConfirmedBy.String(), &row.ConfirmedAt.Time
	}
	return out, nil
}

func incomingTrainingIteration(ctx context.Context, q *db.Queries, ws, process pgtype.UUID) (*TrainingIteration, error) {
	row, err := q.GetIncomingTrainingIteration(ctx, db.GetIncomingTrainingIterationParams{WorkspaceID: ws, SuccessorID: process})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := trainingIterationFromRow(row)
	return &out, err
}

func (s *TrainingDatasetService) iterationSource(ctx context.Context, q *db.Queries, ws, process, run, review, actor pgtype.UUID, sequence int32, digest string) (trainingEvaluationBasis, TrainingAcceptanceReview, StageReviewEvent, error) {
	target, err := s.acceptanceTarget(ctx, q, ws, process, run, actor)
	if err != nil {
		return target.basis, TrainingAcceptanceReview{}, StageReviewEvent{}, err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: review})
	if err != nil {
		return target.basis, TrainingAcceptanceReview{}, StageReviewEvent{}, err
	}
	if row.Checkpoint != "G4" || row.SubjectType != "training_candidate" || row.SubjectID != run {
		return target.basis, TrainingAcceptanceReview{}, StageReviewEvent{}, pgx.ErrNoRows
	}
	view, err := s.acceptanceReview(ctx, q, row, target, actor)
	if err != nil {
		return target.basis, view, StageReviewEvent{}, err
	}
	event := view.Events[len(view.Events)-1]
	if event.Origin != "human" || event.State != "returned" || event.Sequence != sequence ||
		view.ContentDigest != digest || !target.current(view.Evidence, digest) {
		return target.basis, view, event, ErrOntologyExtractionConflict
	}
	reviews, err := q.ListTrainingAcceptanceReviews(ctx, db.ListTrainingAcceptanceReviewsParams{WorkspaceID: ws, SubjectID: run})
	if err != nil {
		return target.basis, view, event, err
	}
	if len(reviews) == 0 || reviews[0].ID != review {
		return target.basis, view, event, ErrOntologyExtractionConflict
	}
	policy, err := s.Processes.reviews().policy(ctx, q, ws, "G4")
	if err == nil && !slices.Contains(policy.EligibleIDs, event.ActorID) {
		err = ErrOntologyExtractionConflict
	}
	return target.basis, view, event, err
}

func (s *TrainingDatasetService) canProposeIteration(ctx context.Context, q *db.Queries, ws, actor pgtype.UUID, p TrainingProcess) (bool, error) {
	if p.CanEdit {
		return true, nil
	}
	policy, err := s.Processes.reviews().policy(ctx, q, ws, "G4")
	if err != nil || slices.Contains(policy.EligibleIDs, actor.String()) {
		return err == nil, err
	}
	squad, err := util.ParseUUID(p.SquadID)
	if err != nil {
		return false, err
	}
	return q.IsSquadMember(ctx, db.IsSquadMemberParams{SquadID: squad, MemberType: "member", MemberID: actor})
}

func validIterationDirection(name, rationale string, selected []string, objective *TrainingObjective) bool {
	if !boundedEvaluationText(name, 160) || !boundedEvaluationText(rationale, 4000) || len(selected) == 0 {
		return false
	}
	areas := []string{"data", "objective", "code", "parameters", "resources", "ontology"}
	seen := map[string]bool{}
	for _, area := range selected {
		if !slices.Contains(areas, area) || seen[area] {
			return false
		}
		seen[area] = true
	}
	if (objective != nil) != seen["objective"] {
		return false
	}
	if objective != nil {
		for _, value := range []string{objective.Goal, objective.Scope, objective.SuccessCriteria, objective.EvaluationProtocol} {
			if !boundedEvaluationText(value, 8000) {
				return false
			}
		}
	}
	return true
}

func (s *TrainingDatasetService) ProposeTrainingIteration(ctx context.Context, ws, process, run, review, actor pgtype.UUID, input TrainingIterationInput) (TrainingIteration, error) {
	var out TrainingIteration
	op, err := util.ParseUUID(input.ClientToken)
	if err != nil || input.ReturnEvent < 2 || !assetSHA.MatchString(input.EvidenceDigest) ||
		!validIterationDirection(input.Name, input.Rationale, input.Areas, input.Objective) ||
		(input.TestRevision != nil && !slices.Contains(input.Areas, "data")) {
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
	requestDigest := extractionDigest([]any{process.String(), run.String(), review.String(), input})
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
	basis, source, receipt, err := s.iterationSource(ctx, q, ws, process, run, review, actor, input.ReturnEvent, input.EvidenceDigest)
	if err != nil {
		return out, err
	}
	test := basis.test
	pinned := TrainingTestBasis{AssetID: test.AssetID, Dataset: TrainingReference{test.VersionID, test.ManifestDigest}, Split: basis.split, Protocol: source.Evidence.Objective.EvaluationProtocol}
	proposal := trainingIterationProposal{
		ReviewID: review.String(), EvidenceDigest: source.ContentDigest, ReturnEvent: receipt, Evidence: source.Evidence,
		Name: input.Name, Areas: input.Areas, Rationale: input.Rationale, Objective: source.Evidence.Objective,
		OriginalTest: pinned, TestBasis: pinned, TestSeparate: basis.spec.Evaluation != nil, TestSplitDigest: iterationSplitDigest(*test, pinned.Split),
	}
	if input.Objective != nil {
		proposal.Objective = *input.Objective
	}
	if input.TestRevision == nil && proposal.Objective.EvaluationProtocol != pinned.Protocol {
		return out, ErrOntologyExtractionConflict
	}
	if revision := input.TestRevision; revision != nil {
		proposal.TestRevised, proposal.TestSeparate, proposal.TestSource = true, true, revision.Source
		proposal.TestBasis, err = s.iterationTestRevision(ctx, q, ws, basis.dataset.Input, pinned, *revision, proposal.Objective.EvaluationProtocol)
		if err != nil {
			return out, err
		}
	}
	row, err := q.CreateTrainingIteration(ctx, db.CreateTrainingIterationParams{
		WorkspaceID: ws, ProcessID: process, ID: dbid.NewV7(), RequestedBy: actor, OperationID: op,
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

func (s *TrainingDatasetService) ConfirmTrainingIteration(ctx context.Context, ws, process, id, actor pgtype.UUID, input TrainingIterationConfirmation) (TrainingIteration, error) {
	var out TrainingIteration
	op, err := util.ParseUUID(input.ClientToken)
	if err != nil || !input.Confirmed || !assetSHA.MatchString(input.ProposalDigest) {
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
	if !p.CanEdit {
		return out, ErrStageReviewForbidden
	}
	key := db.GetTrainingIterationParams{WorkspaceID: ws, ProcessID: process, ID: id}
	row, err := q.GetTrainingIteration(ctx, key)
	if err != nil {
		return out, err
	}
	out, err = trainingIterationFromRow(row)
	if err != nil {
		return out, err
	}
	if out.ProposalDigest != input.ProposalDigest {
		return out, ErrOntologyExtractionConflict
	}
	if row.SuccessorID.Valid {
		if row.ConfirmedBy != actor || row.ConfirmationOperationID != op {
			return out, ErrOntologyExtractionConflict
		}
		return out, tx.Commit(ctx)
	}
	if p.BlockedReason != "" || p.ContentDigest != out.Evidence.ObjectiveDigest {
		return out, ErrOntologyExtractionConflict
	}
	_, err = q.GetConfirmedTrainingIteration(ctx, db.GetConfirmedTrainingIterationParams{WorkspaceID: ws, ProcessID: process})
	if !errors.Is(err, pgx.ErrNoRows) {
		if err == nil {
			err = ErrOntologyExtractionConflict
		}
		return out, err
	}
	proposer, err := util.ParseUUID(out.RequestedBy)
	if err != nil {
		return out, err
	}
	canEdit, err := s.Processes.canEdit(ctx, q, ws, proposer, p.TrainingProcessRevision)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrStageReviewForbidden
	}
	if err != nil {
		return out, err
	}
	proposerView := p
	proposerView.CanEdit = canEdit
	allowed, err := s.canProposeIteration(ctx, q, ws, proposer, proposerView)
	if err != nil {
		return out, err
	}
	if !allowed {
		return out, ErrStageReviewForbidden
	}
	run, err := util.ParseUUID(out.Evidence.TrainingRunID)
	if err != nil {
		return out, err
	}
	review, err := util.ParseUUID(out.ReviewID)
	if err != nil {
		return out, err
	}
	var basis trainingEvaluationBasis
	var event StageReviewEvent
	if out.Feedback == nil {
		basis, _, event, err = s.iterationSource(ctx, q, ws, process, run, review, actor, out.ReturnEvent.Sequence, out.EvidenceDigest)
	} else {
		var feedback TrainingFeedback
		var source TrainingAcceptanceReview
		feedback, basis, source, err = s.feedbackIterationSource(ctx, q, ws, process, actor, *out.Feedback)
		if err == nil {
			if source.ID != out.ReviewID || source.ContentDigest != out.EvidenceDigest ||
				(feedback.Candidate == nil) != (out.Feedback.Candidate == nil) ||
				(feedback.Candidate != nil && *feedback.Candidate != *out.Feedback.Candidate) {
				return out, ErrOntologyExtractionConflict
			}
			event = source.Events[len(source.Events)-1]
		}
	}
	if err != nil {
		return out, err
	}
	if event != out.ReturnEvent {
		return out, ErrOntologyExtractionConflict
	}
	if out.TestRevised {
		revision := TrainingTestRevision{Dataset: out.TestBasis.Dataset, Split: out.TestBasis.Split, Source: out.TestSource}
		if _, err = s.iterationTestRevision(ctx, q, ws, basis.dataset.Input, out.OriginalTest, revision, out.TestBasis.Protocol); err != nil {
			return out, err
		}
	}
	_, err = q.FindTrainingProcessRevisionOperation(ctx, db.FindTrainingProcessRevisionOperationParams{WorkspaceID: ws, OperationID: op})
	if err == nil {
		return out, ErrOntologyExtractionConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	bindings := make([]string, 0, len(p.Roles))
	for _, role := range p.Roles {
		bindings = append(bindings, role.BindingID)
	}
	create := TrainingProcessInput{Name: out.Name, SquadID: p.SquadID, OwnerID: p.OwnerID, BindingIDs: bindings,
		Objective: out.Objective, Reason: out.Rationale, ClientToken: op.String()}
	successor, err := s.Processes.create(ctx, q, ws, actor, create, op, out.ProposalDigest)
	if err != nil {
		return out, err
	}
	if successor.OntologyDigest != p.OntologyDigest || successor.ContractDigest != p.ContractDigest {
		return out, ErrOntologyExtractionConflict
	}
	successorID, err := util.ParseUUID(successor.ID)
	if err != nil {
		return out, err
	}
	row, err = q.ConfirmTrainingIteration(ctx, db.ConfirmTrainingIterationParams{
		WorkspaceID: ws, ProcessID: process, ID: id, SuccessorID: successorID, ConfirmationOperationID: op, ConfirmedBy: actor,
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

func (s *TrainingDatasetService) TrainingIterationHistory(ctx context.Context, ws, process, actor, before pgtype.UUID) (TrainingIterationHistory, error) {
	out := TrainingIterationHistory{WorkspaceID: ws.String(), ProcessID: process.String(), Items: []TrainingIteration{}}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, process, actor)
	if err != nil {
		return out, err
	}
	out.Incoming, err = incomingTrainingIteration(ctx, q, ws, process)
	if err != nil {
		return out, err
	}
	confirmed, err := q.GetConfirmedTrainingIteration(ctx, db.GetConfirmedTrainingIterationParams{WorkspaceID: ws, ProcessID: process})
	if err == nil {
		item, err := trainingIterationFromRow(confirmed)
		if err != nil {
			return out, err
		}
		out.Confirmed = &item
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.CanConfirm = out.Confirmed == nil && p.CanEdit && p.BlockedReason == ""
	rows, err := q.ListTrainingIterations(ctx, db.ListTrainingIterationsParams{WorkspaceID: ws, ProcessID: process, BeforeID: before})
	if err != nil {
		return out, err
	}
	if len(rows) > 25 {
		rows = rows[:25]
		out.NextBefore = rows[len(rows)-1].ID.String()
	}
	for _, row := range rows {
		item, err := trainingIterationFromRow(row)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	return out, tx.Commit(ctx)
}

func iterationSplitDigest(input DatasetInventory, split string) string {
	if input.Manifest == nil {
		return ""
	}
	files := make(map[string]string, len(input.Files))
	for _, file := range input.Files {
		files[file.RelativePath] = file.SHA256
	}
	type sampleEvidence struct {
		Sample DatasetSample
		SHA256 string
	}
	var samples []sampleEvidence
	for _, sample := range input.Manifest.Samples {
		if sample.Split == split && files[sample.Path] != "" {
			samples = append(samples, sampleEvidence{sample, files[sample.Path]})
		}
	}
	if len(samples) == 0 {
		return ""
	}
	slices.SortFunc(samples, func(a, b sampleEvidence) int { return strings.Compare(a.Sample.Path, b.Sample.Path) })
	return extractionDigest(struct {
		Classes  []string
		TaskType string
		Samples  []sampleEvidence
	}{input.Manifest.Classes, input.Metadata.TaskType, samples})
}

func (s *TrainingDatasetService) iterationTestRevision(ctx context.Context, q *db.Queries, ws pgtype.UUID, base TrainingDatasetInput, original TrainingTestBasis, replacement TrainingTestRevision, protocol string) (TrainingTestBasis, error) {
	var out TrainingTestBasis
	if !boundedEvaluationText(replacement.Source, 2000) || !assetSHA.MatchString(replacement.Dataset.ManifestDigest) ||
		replacement.Dataset.VersionID == original.Dataset.VersionID || replacement.Dataset.ManifestDigest == original.Dataset.ManifestDigest ||
		(replacement.Split != "validation" && replacement.Split != "test") || len(protocol) > 2000 {
		return out, ErrOntologyExtractionInvalid
	}
	base.Evaluation = &replacement.Dataset
	inputs, checks, err := s.capture(ctx, q, ws, base)
	if err != nil {
		return out, err
	}
	for _, check := range checks {
		if check.Role == "evaluation" && check.Code != "leakage" {
			return out, ErrOntologyExtractionConflict
		}
	}
	for _, item := range inputs {
		if item.Role == "evaluation" && iterationSplitDigest(item, replacement.Split) != "" {
			return TrainingTestBasis{AssetID: item.AssetID, Dataset: replacement.Dataset, Split: replacement.Split, Protocol: protocol}, nil
		}
	}
	return out, ErrOntologyExtractionConflict
}

// The original test content stays fixed even when its containing training
// dataset receives a new version. Separate evaluation assets remain exact.
func (i TrainingIteration) allowsDataset(in TrainingDatasetInput, inputs []DatasetInventory) bool {
	if i.Feedback != nil && i.Feedback.Candidate != nil && in.Dataset != *i.Feedback.Candidate {
		return false
	}
	if i.TestSeparate {
		if in.Evaluation == nil || *in.Evaluation != i.TestBasis.Dataset {
			return false
		}
		for _, item := range inputs {
			if item.Role == "evaluation" && iterationSplitDigest(item, i.TestBasis.Split) != "" {
				return true
			}
		}
		return false
	}
	if in.Evaluation != nil {
		return false
	}
	for _, item := range inputs {
		if item.Role == "dataset" && i.TestSplitDigest != "" && iterationSplitDigest(item, i.TestBasis.Split) == i.TestSplitDigest {
			return true
		}
	}
	return false
}

func (i TrainingIteration) allowsPlan(spec TrainingSpec) bool {
	if i.TestSeparate {
		return spec.Evaluation != nil && *spec.Evaluation == i.TestBasis.Dataset &&
			spec.EvaluationSplit == i.TestBasis.Split && spec.EvaluationProtocol == i.TestBasis.Protocol
	}
	return spec.Evaluation == nil && (spec.EvaluationSplit == "" || spec.EvaluationSplit == i.TestBasis.Split) &&
		(spec.EvaluationProtocol == "" || spec.EvaluationProtocol == i.TestBasis.Protocol)
}
