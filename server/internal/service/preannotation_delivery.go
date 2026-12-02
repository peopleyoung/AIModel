package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
)

func (s *PreannotationService) delivery(ctx context.Context, q *db.Queries, row db.PreannotationWorkflow) (pa.Workflow, pa.CVATSnapshot, error) {
	flow, err := preannotationWorkflow(ctx, q, row)
	if err != nil {
		return flow, pa.CVATSnapshot{}, err
	}
	flow.Status = pa.StatusValidating
	if err = flow.ValidateForImport(); err != nil {
		return flow, pa.CVATSnapshot{}, err
	}
	for _, item := range flow.Items {
		if err = s.ValidateSource(ctx, row, item); err != nil {
			return flow, pa.CVATSnapshot{}, err
		}
	}
	var baseline pa.CVATSnapshot
	if json.Unmarshal(row.CvatBaseline, &baseline) != nil {
		return flow, baseline, ErrPreannotationConflict
	}
	return flow, baseline, nil
}

func (s *PreannotationService) ExportDelivery(ctx context.Context, workspace, id, user pgtype.UUID) ([]byte, error) {
	q := s.Tasks.Queries
	row, err := q.GetPreannotationWorkflow(ctx, db.GetPreannotationWorkflowParams{WorkspaceID: workspace, ID: id})
	if err != nil {
		return nil, err
	}
	if row.AccountableUserID != user || row.Status != "awaiting_manual_delivery" {
		return nil, ErrPreannotationConflict
	}
	if err = s.authorized(ctx, q, row); err != nil {
		return nil, err
	}
	flow, baseline, err := s.delivery(ctx, q, row)
	if err != nil {
		return nil, err
	}
	return pa.ExportCOCO(flow, baseline.Labels)
}

func (s *PreannotationService) verifyManualDelivery(ctx context.Context, q *db.Queries, row *db.PreannotationWorkflow) error {
	if row.Status != "awaiting_manual_delivery" || row.ImportRequestID.Valid {
		return ErrPreannotationConflict
	}
	if err := s.authorized(ctx, q, *row); err != nil {
		return err
	}
	flow, baseline, err := s.delivery(ctx, q, *row)
	if err != nil {
		return err
	}
	client, err := s.Connection(util.UUIDToString(row.WorkspaceID), row.ConnectionName)
	if err != nil {
		return err
	}
	actual, err := client.Snapshot(ctx, row.CvatTaskID)
	if err != nil {
		return err
	}
	if err = pa.VerifyCVATLabels(actual.Labels, baseline.Labels); err != nil {
		return fmt.Errorf("%w: %s", ErrPreannotationConflict, err)
	}
	expected, err := pa.ExpectedAnnotations(flow, baseline.Labels)
	if err != nil {
		return err
	}
	if err = pa.VerifyCVAT(actual, flow.Items, expected); err != nil {
		return fmt.Errorf("%w: %s", ErrPreannotationConflict, err)
	}
	row.Status = "ready_for_human_review"
	row.LastError = pgtype.Text{}
	row.ImportReceipt, _ = json.Marshal(map[string]any{
		"method": "manual", "verified_at": time.Now().UTC(), "snapshot_sha256": pa.SnapshotDigest(actual),
		"output_sha256": preannotationHash(flow.Items), "images": len(flow.Items), "boxes": len(expected),
	})
	return nil
}

// PreannotationReview identifies the revision read back from the configured task.
type PreannotationReview struct {
	WorkflowID     string `json:"workflow_id"`
	SnapshotDigest string `json:"snapshot_digest"`
	SourceRevision string `json:"source_revision"`
	SampleCount    int    `json:"sample_count"`
	UnmarkedCount  int    `json:"unmarked_count"`
}

func (s *TrainingDatasetService) preannotationReview(ctx context.Context, q *db.Queries, ws, process, workflow pgtype.UUID) (PreannotationReview, []pa.Item, pa.CVATSnapshot, error) {
	var out PreannotationReview
	if s.Preannotation == nil {
		return out, nil, pa.CVATSnapshot{}, ErrOntologyExtractionConflict
	}
	row, err := q.GetPreannotationWorkflow(ctx, db.GetPreannotationWorkflowParams{WorkspaceID: ws, ID: workflow})
	if err != nil {
		return out, nil, pa.CVATSnapshot{}, err
	}
	link, err := q.GetTrainingProcessIssue(ctx, db.GetTrainingProcessIssueParams{WorkspaceID: ws, IssueID: row.IssueID})
	if err != nil {
		return out, nil, pa.CVATSnapshot{}, err
	}
	if link.ProcessID != process {
		return out, nil, pa.CVATSnapshot{}, ErrStageReviewForbidden
	}
	allowed := s.Preannotation.TrainingTargetAllowed
	if allowed == nil || !allowed(ws.String(), row.ConnectionName, row.CvatTaskID) {
		return out, nil, pa.CVATSnapshot{}, ErrStageReviewForbidden
	}
	if row.Status != "ready_for_human_review" && row.Status != "awaiting_manual_delivery" {
		return out, nil, pa.CVATSnapshot{}, ErrOntologyExtractionConflict
	}
	flow, _, err := s.Preannotation.delivery(ctx, q, row)
	if err != nil {
		return out, nil, pa.CVATSnapshot{}, fmt.Errorf("%w: source material must still match the preannotation workflow", ErrOntologyExtractionConflict)
	}
	client, err := s.Preannotation.Connection(ws.String(), row.ConnectionName)
	if err != nil {
		return out, nil, pa.CVATSnapshot{}, ErrPreannotationUnavailable
	}
	snapshot, err := client.Snapshot(ctx, row.CvatTaskID)
	if err != nil {
		return out, nil, snapshot, ErrPreannotationUnavailable
	}
	check, err := client.Snapshot(ctx, row.CvatTaskID)
	if err != nil {
		return out, nil, snapshot, ErrPreannotationUnavailable
	}
	if pa.SnapshotDigest(snapshot) != pa.SnapshotDigest(check) {
		return out, nil, snapshot, ErrOntologyExtractionConflict
	}
	if snapshot.Updated == "" || snapshot.Version < 0 || len(snapshot.Frames) != len(flow.Items) || len(snapshot.Tracks) > 0 || len(snapshot.Tags) > 0 {
		return out, nil, snapshot, ErrOntologyExtractionConflict
	}
	samples := make(map[string]bool, len(flow.Items))
	for _, item := range flow.Items {
		frame := snapshot.Frames[item.Frame]
		if frame.Name != item.Filename || frame.Width != item.Width || frame.Height != item.Height || samples[frame.Name] {
			return out, nil, snapshot, ErrOntologyExtractionConflict
		}
		samples[frame.Name] = true
	}
	labels := make(map[int]string, len(snapshot.Labels))
	names := make(map[string]bool, len(snapshot.Labels))
	for _, label := range snapshot.Labels {
		if label.ID <= 0 || label.Name == "" || labels[label.ID] != "" || names[label.Name] {
			return out, nil, snapshot, ErrOntologyExtractionConflict
		}
		labels[label.ID], names[label.Name] = label.Name, true
	}
	marked := make(map[int]bool, len(flow.Items))
	for _, shape := range snapshot.Shapes {
		if shape.Frame < 0 || shape.Frame >= len(flow.Items) || labels[shape.LabelID] == "" || shape.Type != "rectangle" || len(shape.Points) != 4 || shape.Rotation != 0 || shape.Outside || len(shape.Elements) != 0 || len(shape.Attributes) != 0 {
			return out, nil, snapshot, ErrOntologyExtractionConflict
		}
		frame, p := snapshot.Frames[shape.Frame], shape.Points
		if !(p[0] >= 0 && p[1] >= 0 && p[0] < p[2] && p[1] < p[3] && p[2] <= float64(frame.Width) && p[3] <= float64(frame.Height)) {
			return out, nil, snapshot, ErrOntologyExtractionConflict
		}
		marked[shape.Frame] = true
	}
	out = PreannotationReview{WorkflowID: workflow.String(), SnapshotDigest: pa.SnapshotDigest(snapshot), SourceRevision: fmt.Sprintf("%d / %s", snapshot.Version, snapshot.Updated), SampleCount: len(flow.Items), UnmarkedCount: len(flow.Items) - len(marked)}
	return out, flow.Items, snapshot, nil
}

func (s *TrainingDatasetService) SyncPreannotationReview(ctx context.Context, ws, process, actor, workflow pgtype.UUID) (PreannotationReview, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return PreannotationReview{}, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, process, actor)
	if err != nil {
		return PreannotationReview{}, err
	}
	if !p.CanEdit {
		return PreannotationReview{}, ErrStageReviewForbidden
	}
	if p.BlockedReason != "" {
		return PreannotationReview{}, ErrOntologyExtractionConflict
	}
	out, _, _, err := s.preannotationReview(ctx, q, ws, process, workflow)
	return out, err
}

func (s *TrainingDatasetService) verifyPreannotationReview(ctx context.Context, q *db.Queries, ws, process pgtype.UUID, in TrainingDatasetInput, inputs []DatasetInventory) error {
	fixed := in.Delivery.Preannotation
	if fixed == nil {
		return nil
	}
	workflow, err := util.ParseUUID(fixed.WorkflowID)
	if err != nil || !assetSHA.MatchString(fixed.SnapshotDigest) {
		return ErrOntologyExtractionInvalid
	}
	actual, sources, snapshot, err := s.preannotationReview(ctx, q, ws, process, workflow)
	if err != nil {
		return err
	}
	if *fixed != actual || in.Delivery.Revision != fixed.SourceRevision || len(inputs) == 0 || inputs[0].Manifest == nil || inputs[0].Metadata.TaskType != "detection" {
		return ErrOntologyExtractionConflict
	}
	inventory, manifest := inputs[0], inputs[0].Manifest
	if len(sources) != len(manifest.Samples) || len(snapshot.Labels) != len(manifest.Classes) {
		return ErrOntologyExtractionConflict
	}
	files := make(map[string]string, len(inventory.Files))
	for _, f := range inventory.Files {
		if f.Role == "image" || f.Role == "data" {
			files[f.RelativePath] = f.SHA256
		}
	}
	samples := make(map[string]DatasetSample, len(manifest.Samples))
	for _, sample := range manifest.Samples {
		samples[sample.Path] = sample
	}
	labels := make(map[int]string, len(snapshot.Labels))
	classes := make(map[string]bool, len(manifest.Classes))
	for _, class := range manifest.Classes {
		classes[class] = true
	}
	for _, label := range snapshot.Labels {
		if !classes[label.Name] {
			return ErrOntologyExtractionConflict
		}
		labels[label.ID] = label.Name
	}
	boxesByFrame := make(map[int][]DatasetAnnotation, len(sources))
	for _, shape := range snapshot.Shapes {
		frame, p := snapshot.Frames[shape.Frame], shape.Points
		boxesByFrame[shape.Frame] = append(boxesByFrame[shape.Frame], DatasetAnnotation{
			Class: labels[shape.LabelID], Box: []float64{p[0] / float64(frame.Width), p[1] / float64(frame.Height), p[2] / float64(frame.Width), p[3] / float64(frame.Height)},
		})
	}
	for _, item := range sources {
		sample, found := samples[item.Filename]
		boxes := boxesByFrame[item.Frame]
		if !found || files[item.Filename] != item.SHA256 || len(boxes) != len(sample.Annotations) {
			return ErrOntologyExtractionConflict
		}
		expectedState := "reviewed"
		if len(boxes) == 0 {
			expectedState = "negative"
		}
		if sample.State != expectedState || !matchesReviewedBoxes(boxes, sample.Annotations) {
			return ErrOntologyExtractionConflict
		}
	}
	return nil
}

func matchesReviewedBoxes(expected, actual []DatasetAnnotation) bool {
	// Sorting allows the export to use a different order while preserving
	// multiplicity. The bounds are normalized and compared at export precision.
	compare := func(a, b DatasetAnnotation) int {
		if c := strings.Compare(a.Class, b.Class); c != 0 {
			return c
		}
		return slices.Compare(a.Box, b.Box)
	}
	expected, actual = slices.Clone(expected), slices.Clone(actual)
	slices.SortFunc(expected, compare)
	slices.SortFunc(actual, compare)
	for i, box := range expected {
		if box.Class != actual[i].Class || len(actual[i].Box) != 4 || len(actual[i].Polygon) != 0 {
			return false
		}
		for axis, coordinate := range box.Box {
			if math.Abs(coordinate-actual[i].Box[axis]) > 0.000001 {
				return false
			}
		}
	}
	return true
}

type PreannotationIntent struct {
	ProcessID    string `json:"process_id"`
	WorkflowID   string `json:"workflow_id"`
	OutputDigest string `json:"output_sha256"`
	TargetDigest string `json:"target_digest"`
}

func (s *OntologyBehaviorService) proposePreannotationDelivery(ctx context.Context, q *db.Queries, ws pgtype.UUID, task db.AgentTaskQueue, run *OntologyRunBinding, input OntologyBehaviorRequest) (PreannotationIntent, error) {
	var out PreannotationIntent
	intent := input.WriteIntent
	if intent == nil || intent.Action != "propose_preannotation_import" || intent.ExpectedState != "awaiting_manual_delivery" || intent.TargetState != "ready_for_human_review" || intent.ExpectedRevision != 0 || intent.ReviewID != "" {
		return out, ErrOntologyExtractionInvalid
	}
	id, err := util.ParseUUID(intent.SubjectID)
	if err != nil {
		return out, ErrOntologyExtractionInvalid
	}
	var params struct {
		OutputDigest string `json:"output_sha256"`
	}
	decoder := json.NewDecoder(bytes.NewReader(input.Parameters))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&params) != nil || decoder.Decode(new(any)) != io.EOF || params.OutputDigest != "" && !assetSHA.MatchString(params.OutputDigest) {
		return out, ErrOntologyExtractionInvalid
	}
	if run.TrainingProcess == nil || !task.IssueID.Valid || s.Preannotation == nil || !task.AccountableUserID.Valid {
		return out, ErrStageReviewForbidden
	}
	row, err := q.GetPreannotationWorkflow(ctx, db.GetPreannotationWorkflowParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return out, err
	}
	if row.IssueID != task.IssueID || row.AgentID != task.AgentID || row.AccountableUserID != task.AccountableUserID {
		return out, ErrStageReviewForbidden
	}
	link, err := q.GetTrainingProcessIssue(ctx, db.GetTrainingProcessIssueParams{WorkspaceID: ws, IssueID: row.IssueID})
	if err != nil {
		return out, err
	}
	allowed := s.Preannotation.TrainingTargetAllowed
	if link.ProcessID.String() != run.TrainingProcess.ID || allowed == nil || !allowed(ws.String(), row.ConnectionName, row.CvatTaskID) {
		return out, ErrStageReviewForbidden
	}
	if row.Status != intent.ExpectedState || row.ImportRequestID.Valid {
		return out, ErrOntologyExtractionConflict
	}
	if err = s.Preannotation.authorized(ctx, q, row); err != nil {
		return out, ErrStageReviewForbidden
	}
	flow, baseline, err := s.Preannotation.delivery(ctx, q, row)
	if err != nil {
		return out, ErrOntologyExtractionConflict
	}
	outputDigest := preannotationHash(flow.Items)
	if params.OutputDigest != "" && outputDigest != params.OutputDigest {
		return out, ErrOntologyExtractionConflict
	}
	return PreannotationIntent{ProcessID: link.ProcessID.String(), WorkflowID: id.String(), OutputDigest: outputDigest,
		TargetDigest: extractionDigest([]string{row.ConnectionName, row.CvatTaskID, pa.SnapshotDigest(baseline)})}, nil
}
