package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// DatasetReviewManifest is a managed file inside an immutable asset version.
// Manual delivery attests freshness; the G2 reviewer accepts that claim explicitly.
// Changes to annotations, classes or splits therefore change the asset manifest.
type DatasetReviewManifest struct {
	Schema  string          `json:"schema"`
	Classes []string        `json:"classes"`
	Samples []DatasetSample `json:"samples"`
}
type DatasetSample struct {
	Path        string              `json:"path"`
	Split       string              `json:"split"`
	State       string              `json:"state"`
	Annotations []DatasetAnnotation `json:"annotations"`
}
type DatasetAnnotation struct {
	Class   string      `json:"class"`
	Box     []float64   `json:"box,omitempty"`
	Polygon [][]float64 `json:"polygon,omitempty"`
}
type DatasetDelivery struct {
	Revision        string               `json:"revision"`
	Evidence        string               `json:"evidence"`
	LatestConfirmed bool                 `json:"latest_confirmed"`
	Preannotation   *PreannotationReview `json:"preannotation,omitempty"`
	PendingChanges  bool                 `json:"pending_changes"`
}
type TrainingDatasetInput struct {
	Dataset          TrainingReference  `json:"dataset"`
	BaseModel        *TrainingReference `json:"base_model,omitempty"`
	Evaluation       *TrainingReference `json:"evaluation,omitempty"`
	Delivery         DatasetDelivery    `json:"delivery"`
	ExpectedRevision int32              `json:"expected_revision"`
	ClientToken      string             `json:"client_token"`
	Reason           string             `json:"reason"`
}
type DatasetIssue struct {
	Code string `json:"code"`
	Role string `json:"role"`
	Path string `json:"path"`
}
type DatasetLineage struct {
	SourceVersionID string `json:"source_version_id"`
	Kind            string `json:"kind"`
}
type DatasetInventory struct {
	TrainingInput
	Lineage            []DatasetLineage       `json:"lineage"`
	PublicationStatus  string                 `json:"publication_status"`
	VerificationStatus string                 `json:"verification_status"`
	ReviewStatus       string                 `json:"review_status"`
	TrainingAuthorized bool                   `json:"training_authorized"`
	ImportReceipt      string                 `json:"import_receipt"`
	Metadata           AssetMetadata          `json:"metadata"`
	Manifest           *DatasetReviewManifest `json:"review_manifest"`
}
type TrainingDatasetRevision struct {
	Revision        int32                `json:"revision"`
	ObjectiveDigest string               `json:"objective_digest"`
	Input           TrainingDatasetInput `json:"input"`
	Inputs          []DatasetInventory   `json:"inputs"`
	ContentDigest   string               `json:"content_digest"`
	DeliveredBy     string               `json:"delivered_by"`
	DeliveredAt     string               `json:"delivered_at"`
}
type TrainingDatasetReview struct {
	ID                 string                  `json:"id"`
	WorkspaceID        string                  `json:"workspace_id"`
	ProcessID          string                  `json:"process_id"`
	CreatedAt          string                  `json:"created_at"`
	State              string                  `json:"state"`
	ContentDigest      string                  `json:"content_digest"`
	CanDecide          bool                    `json:"can_decide"`
	WaitingForReviewer bool                    `json:"waiting_for_reviewer"`
	ExpiresAt          string                  `json:"expires_at"`
	Evidence           TrainingDatasetRevision `json:"evidence"`
	Events             []StageReviewEvent      `json:"events"`
}
type TrainingDataset struct {
	WorkspaceID   string                   `json:"workspace_id"`
	ProcessID     string                   `json:"process_id"`
	Current       *TrainingDatasetRevision `json:"current"`
	Checks        []DatasetIssue           `json:"checks"`
	Inputs        []DatasetInventory       `json:"inputs"`
	Reviews       []TrainingDatasetReview  `json:"reviews"`
	State         string                   `json:"state"`
	CanEdit       bool                     `json:"can_edit"`
	CanRequest    bool                     `json:"can_request"`
	BlockedReason string                   `json:"blocked_reason"`
}
type TrainingDatasetService struct {
	Processes     *TrainingProcessService
	Transfers     *AssetTransferService
	Preannotation *PreannotationService
	Executors     *AssetTrainingService
}

func datasetDigest(v TrainingDatasetRevision) string {
	// Live authorization and independent catalog review flags are not G2 evidence.
	// Fixed bytes, geometry, labels and split mappings are bound by each manifest.
	return extractionDigest(struct {
		Objective                string
		Dataset                  TrainingReference
		BaseModel, Evaluation    *TrainingReference
		Delivery                 DatasetDelivery
		DeliveredBy, DeliveredAt string
	}{v.ObjectiveDigest, v.Input.Dataset, v.Input.BaseModel, v.Input.Evaluation, v.Input.Delivery, v.DeliveredBy, v.DeliveredAt})
}
func datasetRevision(row db.TrainingDatasetRevision) (TrainingDatasetRevision, error) {
	var v TrainingDatasetRevision
	if json.Unmarshal(row.Document, &v) != nil || v.Revision != row.Revision || datasetDigest(v) != v.ContentDigest {
		return v, ErrOntologyExtractionConflict
	}
	return v, nil
}
func (s *TrainingDatasetService) capture(ctx context.Context, q *db.Queries, ws pgtype.UUID, in TrainingDatasetInput) ([]DatasetInventory, []DatasetIssue, error) {
	inputs := []DatasetInventory{}
	issues := []DatasetIssue{}
	add := func(code, role, path string) { issues = append(issues, DatasetIssue{code, role, path}) }
	refs := []struct {
		role string
		ref  *TrainingReference
	}{{"dataset", &in.Dataset}, {"base_model", in.BaseModel}, {"evaluation", in.Evaluation}}
	hashes := map[string]string{}
	for _, entry := range refs {
		if entry.ref == nil {
			continue
		}
		id, err := util.ParseUUID(entry.ref.VersionID)
		if err != nil || (entry.ref.ManifestDigest != "" && !assetSHA.MatchString(entry.ref.ManifestDigest)) {
			return nil, nil, ErrOntologyExtractionInvalid
		}
		asset, err := q.GetTrainingVersionAsset(ctx, db.GetTrainingVersionAssetParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return nil, nil, err
		}
		a, err := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: asset})
		if err != nil {
			return nil, nil, err
		}
		v, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: asset, ID: id})
		if err != nil {
			return nil, nil, err
		}
		kind := "dataset"
		if entry.role == "base_model" {
			kind = "model"
		}
		if a.Kind != kind {
			return nil, nil, ErrOntologyExtractionInvalid
		}
		item := DatasetInventory{TrainingInput: TrainingInput{Role: entry.role, AssetID: asset.String(), VersionID: id.String(), ManifestDigest: entry.ref.ManifestDigest, Files: []TrainingInputFile{}}, PublicationStatus: v.PublicationStatus, VerificationStatus: v.VerificationStatus, ReviewStatus: v.ReviewStatus, ImportReceipt: "not_supplied"}
		item.Lineage = []DatasetLineage{}
		relations, e := q.ListAssetVersionRelations(ctx, db.ListAssetVersionRelationsParams{WorkspaceID: ws, AssetID: asset, VersionID: id})
		if e != nil {
			return nil, nil, e
		}
		for _, relation := range relations {
			item.Lineage = append(item.Lineage, DatasetLineage{SourceVersionID: relation.SourceVersionID.String(), Kind: relation.Kind})
		}
		if json.Unmarshal(v.Metadata, &item.Metadata) != nil {
			return nil, nil, ErrOntologyExtractionConflict
		}
		if approval, e := q.GetAssetTrainingApproval(ctx, db.GetAssetTrainingApprovalParams{WorkspaceID: ws, VersionID: id, ManifestDigest: entry.ref.ManifestDigest}); e == nil {
			member, e := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: approval.ActorID})
			item.TrainingAuthorized = e == nil && (member.Role == "owner" || member.Role == "admin")
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return nil, nil, e
		}
		files, err := q.ListAssetFiles(ctx, db.ListAssetFilesParams{WorkspaceID: ws, AssetID: asset, VersionID: id, PageLimit: 1002})
		if err != nil {
			return nil, nil, err
		}
		receipts, err := q.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{WorkspaceID: ws, AssetID: asset, VersionID: id})
		if err != nil {
			return nil, nil, err
		}
		digest, verified, err := assetManifest(kind, v.Metadata, files, receipts)
		if err != nil {
			return nil, nil, err
		}
		if a.ArchivedAt.Valid || v.PublicationStatus != "published" || v.VerificationStatus != "verified" || !verified || digest == "" || digest != entry.ref.ManifestDigest || v.ManifestDigest.String != digest {
			add("input_not_fixed", entry.role, "")
		}
		receiptByID := map[pgtype.UUID]db.AssetObjectReceipt{}
		for _, r := range receipts {
			receiptByID[r.FileID] = r
		}
		proofCount := 0
		for _, f := range files {
			var size *int64
			if f.SizeBytes.Valid {
				n := f.SizeBytes.Int64
				size = &n
			}
			item.Files = append(item.Files, TrainingInputFile{ID: f.ID.String(), AssetFileInput: AssetFileInput{RelativePath: f.RelativePath, Role: f.Role, SizeBytes: size, SHA256: f.Sha256.String, ContentType: f.ContentType}})
			receipt, ok := receiptByID[f.ID]
			if !ok || s.Transfers == nil || s.Transfers.Bytes == nil || receipt.StoreID != s.Transfers.Bytes.ID() {
				add("unread_file", entry.role, f.RelativePath)
				continue
			}
			// Read only ledger-authorized keys; user paths never reach the byte store.
			reader, e := s.Transfers.Bytes.Open(ctx, receipt.ObjectKey, nil)
			if e != nil {
				add("unread_file", entry.role, f.RelativePath)
				continue
			}
			h := sha256.New()
			var raw []byte
			var count int64
			if f.Role == "review_manifest" && entry.role != "base_model" {
				proofCount++
				raw, e = io.ReadAll(io.LimitReader(reader, (1<<20)+1))
				count = int64(len(raw))
				_, _ = h.Write(raw)
				if count > 1<<20 {
					e = ErrAssetInvalid
				}
			} else {
				count, e = io.Copy(h, io.LimitReader(reader, receipt.SizeBytes+1))
			}
			closeErr := reader.Close()
			if e != nil || closeErr != nil || count != receipt.SizeBytes || hex.EncodeToString(h.Sum(nil)) != receipt.Sha256 {
				add("unread_file", entry.role, f.RelativePath)
				continue
			}
			if f.Role == "review_manifest" && entry.role != "base_model" {
				var manifest DatasetReviewManifest
				if DecodeAssetInput(strings.NewReader(string(raw)), &manifest) != nil || manifest.Schema != "multica-dataset-review/v1" {
					add("invalid_review_manifest", entry.role, f.RelativePath)
				} else {
					item.Manifest = &manifest
				}
			}
		}
		if entry.role != "base_model" {
			if proofCount != 1 || item.Manifest == nil {
				add("review_manifest_required", entry.role, "")
			} else {
				validateDatasetInventory(item, hashes, add)
			}
		}
		if entry.role != "base_model" && item.Manifest != nil {
			if err := checkFeedbackDataset(ctx, q, ws, id, item, add); err != nil {
				return nil, nil, err
			}
		}
		inputs = append(inputs, item)
	}
	if !in.Delivery.LatestConfirmed || in.Delivery.PendingChanges || strings.TrimSpace(in.Delivery.Revision) == "" || strings.TrimSpace(in.Delivery.Evidence) == "" {
		add("latest_review_required", "dataset", "")
	}
	return inputs, issues, nil
}
func validateDatasetInventory(item DatasetInventory, hashes map[string]string, add func(string, string, string)) {
	m := item.Manifest
	if len(item.Files) > 1001 {
		add("too_many_files", item.Role, "")
	}
	if len(m.Classes) == 0 || len(m.Classes) > 200 || !slices.Equal(m.Classes, item.Metadata.Classes) {
		add("label_mapping", item.Role, "")
	}
	if len(m.Samples) > 1000 {
		add("too_many_samples", item.Role, "")
	}
	classes := map[string]bool{}
	for _, c := range m.Classes {
		if strings.TrimSpace(c) == "" || classes[c] {
			add("label_mapping", item.Role, "")
		}
		classes[c] = true
	}
	byPath := map[string]TrainingInputFile{}
	for _, f := range item.Files {
		if f.Role == "data" || f.Role == "image" {
			byPath[f.RelativePath] = f
		}
	}
	seen := map[string]bool{}
	training, evaluation := 0, 0
	geometryVertices := 0
	for _, sample := range m.Samples {
		f, ok := byPath[sample.Path]
		if !ok || seen[sample.Path] {
			add("coverage", item.Role, sample.Path)
		}
		seen[sample.Path] = true
		if !slices.Contains([]string{"train", "validation", "test"}, sample.Split) || item.Role == "evaluation" && sample.Split == "train" {
			add("split", item.Role, sample.Path)
		}
		if sample.Split == "train" {
			training++
		} else {
			evaluation++
		}
		group := item.Role + ":" + sample.Split
		if f.SHA256 != "" {
			if prior, exists := hashes[f.SHA256]; exists && prior != group {
				add("leakage", item.Role, sample.Path)
			}
			hashes[f.SHA256] = group
		}
		if sample.State != "reviewed" && sample.State != "negative" {
			add("unprocessed_sample", item.Role, sample.Path)
		}
		if sample.State == "negative" && len(sample.Annotations) != 0 || sample.State == "reviewed" && len(sample.Annotations) == 0 {
			add("annotation_state", item.Role, sample.Path)
		}
		for _, annotation := range sample.Annotations {
			if !classes[annotation.Class] {
				add("label_mapping", item.Role, sample.Path)
			}
			valid := true
			switch item.Metadata.TaskType {
			case "classification":
				valid = len(annotation.Box) == 0 && len(annotation.Polygon) == 0
			case "detection":
				valid = len(annotation.Box) == 4 && len(annotation.Polygon) == 0
				if valid {
					b := annotation.Box
					valid = b[2] > 0 && b[3] > 0 && b[0]+b[2] <= 1 && b[1]+b[3] <= 1
					for _, n := range b {
						valid = valid && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n <= 1
					}
				}
			case "segmentation":
				vertices := len(annotation.Polygon)
				valid = len(annotation.Box) == 0 && vertices <= 512 && geometryVertices+vertices <= 20000 && validDatasetPolygon(annotation.Polygon)
				if valid {
					geometryVertices += vertices
				}
			default:
				valid = false
			}
			if !valid {
				add("geometry", item.Role, sample.Path)
			}
		}
	}
	if item.Role == "dataset" && training == 0 || item.Role == "evaluation" && evaluation == 0 {
		add("split", item.Role, "")
	}
	for path := range byPath {
		if !seen[path] {
			add("coverage", item.Role, path)
		}
	}
	if item.Metadata.SampleCount != nil && *item.Metadata.SampleCount != int64(len(m.Samples)) {
		add("coverage", item.Role, "")
	}
	if !slices.Contains([]string{"classification", "detection", "segmentation"}, item.Metadata.TaskType) {
		add("unsupported_task", item.Role, "")
	}
}

func validDatasetPolygon(points [][]float64) bool {
	if len(points) < 3 || len(points) > 512 {
		return false
	}
	for _, p := range points {
		if len(p) != 2 {
			return false
		}
		for _, n := range p {
			if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1 {
				return false
			}
		}
	}
	// Accept both implicit and explicit closure without changing the saved evidence.
	if slices.Equal(points[0], points[len(points)-1]) {
		points = points[:len(points)-1]
	}
	if len(points) < 3 {
		return false
	}
	cross := func(a, b, c []float64) float64 {
		return (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0])
	}
	area := 0.0
	for i, a := range points {
		b := points[(i+1)%len(points)]
		if slices.Equal(a, b) {
			return false
		}
		area += a[0]*b[1] - b[0]*a[1]
		for j := i + 1; j < len(points); j++ {
			if j == i+1 || i == 0 && j == len(points)-1 {
				continue
			}
			c, d := points[j], points[(j+1)%len(points)]
			if math.Max(a[0], b[0]) < math.Min(c[0], d[0]) || math.Max(c[0], d[0]) < math.Min(a[0], b[0]) || math.Max(a[1], b[1]) < math.Min(c[1], d[1]) || math.Max(c[1], d[1]) < math.Min(a[1], b[1]) {
				continue
			}
			abC, abD, cdA, cdB := cross(a, b, c), cross(a, b, d), cross(c, d, a), cross(c, d, b)
			if (abC <= 0 && abD >= 0 || abD <= 0 && abC >= 0) && (cdA <= 0 && cdB >= 0 || cdB <= 0 && cdA >= 0) {
				return false
			}
		}
	}
	return area != 0
}

func (s *TrainingDatasetService) latest(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) (*TrainingDatasetRevision, error) {
	row, err := q.LatestTrainingDatasetRevision(ctx, db.LatestTrainingDatasetRevisionParams{WorkspaceID: ws, ProcessID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := datasetRevision(row)
	return &v, err
}
func (s *TrainingDatasetService) reviewView(ctx context.Context, q *db.Queries, row db.StageReview, actor pgtype.UUID, current bool) (TrainingDatasetReview, error) {
	var evidence TrainingDatasetRevision
	if json.Unmarshal(row.Document, &evidence) != nil || datasetDigest(evidence) != row.ContentDigest || evidence.ContentDigest != row.ContentDigest {
		return TrainingDatasetReview{}, ErrOntologyExtractionConflict
	}
	events, policy, err := s.Processes.reviews().refresh(ctx, q, row, current, actor)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	last := events[len(events)-1]
	if !current && last.State == "approved" {
		e, err := appendStageEvent(ctx, q, row, last.Sequence+1, actor, newReviewUUID(), "system", "invalidated", "Fixed inputs, freshness evidence, objective or live data checks changed.")
		if err != nil {
			return TrainingDatasetReview{}, err
		}
		events = append(events, e)
		last = e
	}
	out := TrainingDatasetReview{ID: row.ID.String(), WorkspaceID: row.WorkspaceID.String(), ProcessID: row.SubjectID.String(), CreatedAt: row.CreatedAt.Time.UTC().Format(time.RFC3339Nano), State: last.State, ContentDigest: row.ContentDigest, CanDecide: current && slices.Contains(policy.EligibleIDs, actor.String()) && (last.State == "pending" || last.State == "approved"), WaitingForReviewer: len(policy.EligibleIDs) == 0, ExpiresAt: row.ExpiresAt.Time.UTC().Format(time.RFC3339Nano), Evidence: evidence, Events: []StageReviewEvent{}}
	for _, event := range events {
		out.Events = append(out.Events, stageEvent(event))
	}
	return out, nil
}
func (s *TrainingDatasetService) view(ctx context.Context, q *db.Queries, ws, id, actor pgtype.UUID, p TrainingProcess) (TrainingDataset, error) {
	out := TrainingDataset{WorkspaceID: ws.String(), ProcessID: id.String(), State: "waiting", BlockedReason: "dataset_required", CanEdit: p.CanEdit && p.BlockedReason == "", Checks: []DatasetIssue{}, Inputs: []DatasetInventory{}, Reviews: []TrainingDatasetReview{}}
	current, err := s.latest(ctx, q, ws, id)
	if err != nil {
		return out, err
	}
	out.Current = current
	if current != nil {
		out.Inputs, out.Checks, err = s.capture(ctx, q, ws, current.Input)
		if err != nil {
			return out, err
		}
		out.BlockedReason = ""
		if len(out.Checks) > 0 {
			out.BlockedReason = "data_checks_failed"
		}
		if current.ObjectiveDigest != p.ContentDigest {
			out.BlockedReason = "objective_changed"
		}
		if out.BlockedReason == "" {
			out.State = "ready"
			out.CanRequest = out.CanEdit
		}
	}
	if p.BlockedReason != "" {
		out.BlockedReason = "g1_required"
		out.CanEdit = false
		out.CanRequest = false
	}
	rows, err := q.ListStageReviews(ctx, db.ListStageReviewsParams{WorkspaceID: ws, SubjectType: "training_dataset", SubjectID: id, BeforeTime: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}, BeforeID: pgtype.UUID{Bytes: [16]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255}, Valid: true}, Limit: 26})
	if err != nil {
		return out, err
	}
	newest := false
	for _, row := range rows {
		matches := current != nil && row.ContentDigest == current.ContentDigest && out.BlockedReason == ""
		v, e := s.reviewView(ctx, q, row, actor, matches)
		if e != nil {
			return out, e
		}
		out.Reviews = append(out.Reviews, v)
		if matches && !newest {
			newest = true
			out.State = v.State
			out.CanRequest = out.CanEdit && v.State != "pending" && v.State != "approved"
			if v.State == "approved" {
				out.State = "frozen"
			}
		}
	}
	if out.BlockedReason != "" {
		out.State = "waiting"
		out.CanRequest = false
	}
	return out, nil
}
func (s *TrainingDatasetService) Get(ctx context.Context, ws, id, actor pgtype.UUID) (TrainingDataset, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingDataset{}, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, id, actor)
	if err != nil {
		return TrainingDataset{}, err
	}
	out, err := s.view(ctx, q, ws, id, actor, p)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
func (s *TrainingDatasetService) Save(ctx context.Context, ws, id, actor pgtype.UUID, in TrainingDatasetInput) (TrainingDataset, error) {
	operation, err := util.ParseUUID(in.ClientToken)
	if err != nil || in.ExpectedRevision < 0 || in.ExpectedRevision >= math.MaxInt32-1 || strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 4000 || len(in.Delivery.Revision) > 500 || len(in.Delivery.Evidence) > 8000 {
		return TrainingDataset{}, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingDataset{}, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, id, actor)
	if err != nil {
		return TrainingDataset{}, err
	}
	if !p.CanEdit {
		return TrainingDataset{}, ErrStageReviewForbidden
	}
	if p.BlockedReason != "" {
		return TrainingDataset{}, ErrOntologyExtractionConflict
	}
	retry, e := q.FindTrainingDatasetOperation(ctx, db.FindTrainingDatasetOperationParams{WorkspaceID: ws, OperationID: operation})
	if e == nil {
		if retry.ProcessID != id || retry.ChangedBy != actor || retry.InputDigest != extractionDigest(in) {
			return TrainingDataset{}, ErrOntologyExtractionConflict
		}
	} else {
		if !errors.Is(e, pgx.ErrNoRows) {
			return TrainingDataset{}, e
		}
		prior, e := s.latest(ctx, q, ws, id)
		if e != nil {
			return TrainingDataset{}, e
		}
		revision := int32(0)
		if prior != nil {
			revision = prior.Revision
		}
		if in.ExpectedRevision != revision {
			return TrainingDataset{}, ErrOntologyExtractionConflict
		}
		inputs, _, e := s.capture(ctx, q, ws, in)
		if e != nil {
			return TrainingDataset{}, e
		}
		iteration, e := incomingTrainingIteration(ctx, q, ws, id)
		if e != nil {
			return TrainingDataset{}, e
		}
		if iteration != nil && !iteration.allowsDataset(in, inputs) {
			return TrainingDataset{}, ErrOntologyExtractionConflict
		}
		if err = s.verifyPreannotationReview(ctx, q, ws, id, in, inputs); err != nil {
			return TrainingDataset{}, err
		}
		v := TrainingDatasetRevision{Revision: revision + 1, ObjectiveDigest: p.ContentDigest, Input: in, Inputs: inputs, DeliveredBy: actor.String(), DeliveredAt: time.Now().UTC().Format(time.RFC3339Nano)}
		v.ContentDigest = datasetDigest(v)
		raw, _ := json.Marshal(v)
		if _, err = q.CreateTrainingDatasetRevision(ctx, db.CreateTrainingDatasetRevisionParams{WorkspaceID: ws, ProcessID: id, Revision: v.Revision, OperationID: operation, InputDigest: extractionDigest(in), Document: raw, ChangedBy: actor}); err != nil {
			return TrainingDataset{}, err
		}
	}
	out, err := s.view(ctx, q, ws, id, actor, p)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
func (s *TrainingDatasetService) Request(ctx context.Context, ws, id, actor pgtype.UUID, in TrainingProcessReviewInput) (TrainingDatasetReview, error) {
	operation, err := util.ParseUUID(in.ClientToken)
	if err != nil {
		return TrainingDatasetReview{}, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, id, actor)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	if !p.CanEdit {
		return TrainingDatasetReview{}, ErrStageReviewForbidden
	}
	data, err := s.view(ctx, q, ws, id, actor, p)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	if data.Current == nil || data.BlockedReason != "" || data.Current.ContentDigest != in.ContentDigest || data.Current.Revision != in.ExpectedRevision {
		return TrainingDatasetReview{}, ErrOntologyExtractionConflict
	}
	retry, e := q.FindStageReviewOperation(ctx, db.FindStageReviewOperationParams{WorkspaceID: ws, OperationID: operation})
	if e == nil {
		if retry.SubjectType != "training_dataset" || retry.SubjectID != id || retry.ContentDigest != in.ContentDigest || retry.RequestedBy != actor {
			return TrainingDatasetReview{}, ErrOntologyExtractionConflict
		}
		v, e := s.reviewView(ctx, q, retry, actor, true)
		if e != nil {
			return v, e
		}
		return v, tx.Commit(ctx)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return TrainingDatasetReview{}, e
	}
	if !data.CanRequest {
		return TrainingDatasetReview{}, ErrOntologyExtractionConflict
	}
	if err = s.verifyPreannotationReview(ctx, q, ws, id, data.Current.Input, data.Inputs); err != nil {
		return TrainingDatasetReview{}, err
	}
	policy, err := s.Processes.reviews().policy(ctx, q, ws, "G2")
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	evidence := *data.Current
	evidence.Inputs = data.Inputs
	document, _ := json.Marshal(evidence)
	scope, _ := json.Marshal(map[string]string{"workspace_id": ws.String(), "process_id": id.String()})
	row, err := q.CreateStageReview(ctx, db.CreateStageReviewParams{WorkspaceID: ws, ID: newReviewUUID(), OperationID: operation, Checkpoint: "G2", SubjectType: "training_dataset", SubjectID: id, Action: "freeze_dataset", ContentDigest: in.ContentDigest, OntologyVersion: p.OntologyDigest, ConnectorVersions: []byte("[]"), TargetState: "training_planning", Scope: scope, PolicyRevision: policy.Revision, RequestedBy: actor, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true}, Document: document})
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	if _, err = appendStageEvent(ctx, q, row, 1, actor, newReviewUUID(), "human", "pending", "Requested G2 review of fixed managed content and manual latest-review delivery."); err != nil {
		return TrainingDatasetReview{}, err
	}
	out, err := s.reviewView(ctx, q, row, actor, true)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
func (s *TrainingDatasetService) Decide(ctx context.Context, ws, id, review, actor pgtype.UUID, in StageReviewDecision) (TrainingDatasetReview, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, id, actor)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	data, err := s.view(ctx, q, ws, id, actor, p)
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: review})
	if err != nil {
		return TrainingDatasetReview{}, err
	}
	if row.SubjectType != "training_dataset" || row.SubjectID != id || row.Checkpoint != "G2" {
		return TrainingDatasetReview{}, pgx.ErrNoRows
	}
	current := data.Current != nil && data.Current.ContentDigest == row.ContentDigest && data.BlockedReason == ""
	if current && in.Action == "approve" {
		if err = s.verifyPreannotationReview(ctx, q, ws, id, data.Current.Input, data.Inputs); err != nil {
			return TrainingDatasetReview{}, err
		}
	}
	_, err = s.Processes.reviews().decide(ctx, q, row, actor, in, current)
	if err != nil {
		if errors.Is(err, ErrOntologyExtractionConflict) {
			if e := tx.Commit(ctx); e != nil {
				return TrainingDatasetReview{}, e
			}
		}
		return TrainingDatasetReview{}, err
	}
	out, err := s.reviewView(ctx, q, row, actor, current)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
func (s *TrainingDatasetService) History(ctx context.Context, ws, id, actor pgtype.UUID, before int32) ([]TrainingDatasetRevision, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = q.GetTrainingProcess(ctx, db.GetTrainingProcessParams{WorkspaceID: ws, ID: id}); err != nil {
		return nil, err
	}
	rows, err := q.ListTrainingDatasetRevisions(ctx, db.ListTrainingDatasetRevisionsParams{WorkspaceID: ws, ProcessID: id, Revision: before})
	if err != nil {
		return nil, err
	}
	out := []TrainingDatasetRevision{}
	for _, row := range rows {
		v, e := datasetRevision(row)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, tx.Commit(ctx)
}

func (s *TrainingDatasetService) ReviewHistory(ctx context.Context, ws, id, actor pgtype.UUID, before time.Time, beforeID pgtype.UUID) ([]TrainingDatasetReview, string, error) {
	tx, q, err := s.Processes.publications().begin(ctx, ws, actor)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback(ctx)
	p, err := s.Processes.view(ctx, q, ws, id, actor)
	if err != nil {
		return nil, "", err
	}
	data, err := s.view(ctx, q, ws, id, actor, p)
	if err != nil {
		return nil, "", err
	}
	rows, err := q.ListStageReviews(ctx, db.ListStageReviewsParams{WorkspaceID: ws, SubjectType: "training_dataset", SubjectID: id, BeforeTime: pgtype.Timestamptz{Time: before, Valid: true}, BeforeID: beforeID, Limit: 26})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > 25 {
		next = rows[24].CreatedAt.Time.UTC().Format(time.RFC3339Nano) + "|" + rows[24].ID.String()
		rows = rows[:25]
	}
	out := []TrainingDatasetReview{}
	for _, row := range rows {
		current := data.Current != nil && data.Current.ContentDigest == row.ContentDigest && data.BlockedReason == ""
		v, e := s.reviewView(ctx, q, row, actor, current)
		if e != nil {
			return nil, "", e
		}
		out = append(out, v)
	}
	return out, next, tx.Commit(ctx)
}
