package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Phase 2 extensible workflow activity and lineage enum constants.
const (
	WorkflowActivityKindImport         = "import"
	WorkflowActivityKindDataProcessing = "data_processing"
	WorkflowActivityKindAnnotation     = "annotation"
	WorkflowActivityKindTraining       = "training"
	WorkflowActivityKindEvaluation     = "evaluation"
	WorkflowActivityKindConversion     = "conversion"
	WorkflowActivityKindAudit          = "audit"
	WorkflowActivityKindUnknown        = "unknown"

	LineageNodeKindAssetVersion = "asset_version"
	LineageNodeKindPlannedAsset = "planned_asset"
	LineageNodeKindUnknown      = "unknown"

	LineageRelationKindDerivedFrom   = "derived_from"
	LineageRelationKindFineTunedFrom = "fine_tuned_from"
	LineageRelationKindConvertedFrom = "converted_from"
	LineageRelationKindEvaluatedOn   = "evaluated_on"
	LineageRelationKindUnknown       = "unknown"

	maxLineageNodes = 12
)

type LinkedIssueRef struct {
	ID               string    `json:"id"`
	Identifier       string    `json:"identifier"`
	Title            string    `json:"title"`
	Status           string    `json:"status"`
	StatusCategory   string    `json:"status_category"`
	StatusName       string    `json:"status_name"`
	StatusColor      string    `json:"status_color"`
	AssigneeType     *string   `json:"assignee_type"`
	AssigneeID       *string   `json:"assignee_id"`
	AssigneeName     string    `json:"assignee_name"`
	ParentIssueID    *string   `json:"parent_issue_id"`
	ParentIdentifier string    `json:"parent_identifier"`
	Stage            *int32    `json:"stage"`
	RelationRole     string    `json:"relation_role"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type LinkedIssueSummary struct {
	TotalLinkedIssues int             `json:"total_linked_issues"`
	ActiveIssueCount  int             `json:"active_issue_count"`
	PrimaryIssue      *LinkedIssueRef `json:"primary_issue"`
}

type LineageNode struct {
	AssetID      string `json:"asset_id"`
	VersionID    string `json:"version_id"`
	AssetName    string `json:"asset_name"`
	VersionLabel string `json:"version_label"`
	Kind         string `json:"kind"`
	NodeKind     string `json:"node_kind"`
	Readiness    string `json:"readiness"`
	IsCurrent    bool   `json:"is_current"`
	Depth        int32  `json:"depth"`
}

type LineageEdge struct {
	SourceVersionID     string  `json:"source_version_id"`
	TargetVersionID     string  `json:"target_version_id"`
	RelationKind        string  `json:"relation_kind"`
	ActionKind          string  `json:"action_kind"`
	IssueID             *string `json:"issue_id"`
	IssueIdentifier     string  `json:"issue_identifier"`
	IssueStatus         string  `json:"issue_status"`
	IssueStatusCategory string  `json:"issue_status_category"`
}

type AssetLineageGraph struct {
	MaxDepth            int32         `json:"max_depth"`
	TruncatedUpstream   bool          `json:"truncated_upstream"`
	TruncatedDownstream bool          `json:"truncated_downstream"`
	Nodes               []LineageNode `json:"nodes"`
	Edges               []LineageEdge `json:"edges"`
}

type WorkflowOutputAssetRef struct {
	AssetID      string `json:"asset_id"`
	VersionID    string `json:"version_id"`
	AssetName    string `json:"asset_name"`
	VersionLabel string `json:"version_label"`
	Kind         string `json:"kind"`
}

type WorkflowLinkedIssue struct {
	LinkedIssueRef
	Sources      []string                 `json:"sources"`
	OutputAssets []WorkflowOutputAssetRef `json:"output_assets"`
}

type WorkflowActivityItem struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"`
	Status          string         `json:"status"`
	Title           string         `json:"title"`
	Summary         string         `json:"summary"`
	IssueID         *string        `json:"issue_id"`
	IssueIdentifier string         `json:"issue_identifier"`
	VersionID       *string        `json:"version_id"`
	ActorType       string         `json:"actor_type"`
	ActorName       string         `json:"actor_name"`
	OccurredAt      time.Time      `json:"occurred_at"`
	Metadata        map[string]any `json:"metadata,omitempty"`
}

type AssetEvaluationSummary struct {
	ID                string          `json:"id"`
	TrainingRunID     *string         `json:"training_run_id"`
	ModelVersionID    string          `json:"model_version_id"`
	DatasetVersionID  *string         `json:"dataset_version_id"`
	DatasetManifest   string          `json:"dataset_manifest"`
	Split             string          `json:"split"`
	Protocol          string          `json:"protocol"`
	CodeSHA256        string          `json:"code_sha256"`
	EnvironmentSHA256 string          `json:"environment_sha256"`
	Device            string          `json:"device"`
	Metrics           json.RawMessage `json:"metrics"`
	ContextDigest     string          `json:"context_digest"`
	Source            string          `json:"source"`
	CreatedAt         time.Time       `json:"created_at"`
}

type AssetWorkflowResponse struct {
	AssetID          string                   `json:"asset_id"`
	VersionID        string                   `json:"version_id"`
	Lineage          AssetLineageGraph        `json:"lineage"`
	LinkedIssues     []WorkflowLinkedIssue    `json:"linked_issues"`
	Activities       []WorkflowActivityItem   `json:"activities"`
	LatestEvaluation *AssetEvaluationSummary  `json:"latest_evaluation"`
	Evaluations      []AssetEvaluationSummary `json:"evaluations"`
}

type IssueLinkedAssetItem struct {
	AssetID            string     `json:"asset_id"`
	VersionID          string     `json:"version_id"`
	AssetName          string     `json:"asset_name"`
	VersionLabel       string     `json:"version_label"`
	Kind               string     `json:"kind"`
	PublicationStatus  string     `json:"publication_status"`
	VerificationStatus string     `json:"verification_status"`
	ReviewStatus       string     `json:"review_status"`
	ArchivedAt         *time.Time `json:"archived_at"`
	Sources            []string   `json:"sources"`
}

type IssueLinkedAssetsResponse struct {
	IssueID         string                 `json:"issue_id"`
	IssueIdentifier string                 `json:"issue_identifier"`
	Inputs          []IssueLinkedAssetItem `json:"inputs"`
	Outputs         []IssueLinkedAssetItem `json:"outputs"`
}

// PrimaryIssuePriorityWeight returns the deterministic priority weight for choosing
// an asset's single primary display issue.
func PrimaryIssuePriorityWeight(status, category string) int {
	switch status {
	case "blocked":
		return 100
	case "in_review":
		return 90
	case "in_progress":
		return 80
	}
	if category == "started" {
		return 75
	}
	if status == "todo" {
		return 60
	}
	if status != "backlog" && category == "unstarted" {
		return 55
	}
	if status == "backlog" {
		return 50
	}
	if status == "done" || category == "done" {
		return 30
	}
	if status == "cancelled" || category == "closed" {
		return 10
	}
	return 0
}

func isActiveIssueCategory(category string) bool {
	return category != "done" && category != "closed"
}

func deriveAssetReadiness(archived bool, pubStatus, verStatus, revStatus string) string {
	if archived {
		return "archived"
	}
	if verStatus == "failed" {
		return "verification_failed"
	}
	if revStatus == "rejected" {
		return "review_rejected"
	}
	if pubStatus == "draft" {
		return "draft"
	}
	if pubStatus == "published" && verStatus == "verified" && revStatus == "approved" {
		return "approved"
	}
	return "published"
}

func uuidPtrFromPG(u pgtype.UUID) *string {
	if !u.Valid {
		return nil
	}
	s := util.UUIDToString(u)
	return &s
}

func textPtrFromPG(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

func int32PtrFromPG(v pgtype.Int4) *int32 {
	if !v.Valid {
		return nil
	}
	n := v.Int32
	return &n
}

func parseIssueIdentifierFilter(raw string) (prefix string, number int32, ok bool) {
	idx := strings.LastIndex(raw, "-")
	if idx <= 0 || idx >= len(raw)-1 {
		return "", 0, false
	}
	p := strings.TrimSpace(raw[:idx])
	n, err := strconv.ParseInt(strings.TrimSpace(raw[idx+1:]), 10, 32)
	if p == "" || err != nil || n <= 0 {
		return "", 0, false
	}
	return p, int32(n), true
}

func (s *AssetService) resolveIssueFilterID(ctx context.Context, ws pgtype.UUID, raw string) (pgtype.UUID, bool, error) {
	if raw == "" {
		return pgtype.UUID{}, true, nil
	}
	if id, err := util.ParseUUID(raw); err == nil {
		return id, true, nil
	}
	prefix, num, ok := parseIssueIdentifierFilter(raw)
	if !ok {
		return pgtype.UUID{}, false, assetInvalid("invalid issue_id filter")
	}
	workspace, err := s.Queries.GetWorkspace(ctx, ws)
	if err != nil {
		return pgtype.UUID{}, false, err
	}
	if !strings.EqualFold(workspace.IssuePrefix, prefix) {
		return pgtype.UUID{}, false, nil
	}
	issue, err := s.Queries.GetIssueByNumber(ctx, db.GetIssueByNumberParams{
		WorkspaceID: ws,
		Number:      num,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, false, nil
		}
		return pgtype.UUID{}, false, err
	}
	return issue.ID, true, nil
}

func compareLinkedIssueRef(a, b LinkedIssueRef) int {
	wa := PrimaryIssuePriorityWeight(a.Status, a.StatusCategory)
	wb := PrimaryIssuePriorityWeight(b.Status, b.StatusCategory)
	if wa != wb {
		if wa > wb {
			return -1
		}
		return 1
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		return 1
	}
	// Tie-breaker: issue_id DESC.
	return strings.Compare(b.ID, a.ID)
}

func (s *AssetService) batchLinkedIssueSummaries(ctx context.Context, ws pgtype.UUID, assetIDs []pgtype.UUID) (map[pgtype.UUID]*LinkedIssueSummary, error) {
	out := make(map[pgtype.UUID]*LinkedIssueSummary, len(assetIDs))
	if len(assetIDs) == 0 {
		return out, nil
	}
	rows, err := s.Queries.ListAssetLinkedIssuesBatch(ctx, db.ListAssetLinkedIssuesBatchParams{
		WorkspaceID: ws,
		AssetIds:    assetIDs,
	})
	if err != nil {
		return nil, err
	}

	type assetIssues map[pgtype.UUID]LinkedIssueRef
	grouped := make(map[pgtype.UUID]assetIssues, len(assetIDs))
	for _, r := range rows {
		m, ok := grouped[r.AssetID]
		if !ok {
			m = make(assetIssues)
			grouped[r.AssetID] = m
		}
		if existing, dup := m[r.IssueID]; dup {
			// Prefer "output" deterministically when an asset is both input and output for the same issue.
			if existing.RelationRole != "output" && r.RelationRole == "output" {
				existing.RelationRole = "output"
				m[r.IssueID] = existing
			}
			continue
		}
		m[r.IssueID] = LinkedIssueRef{
			ID:               util.UUIDToString(r.IssueID),
			Identifier:       r.Identifier,
			Title:            r.Title,
			Status:           r.Status,
			StatusCategory:   r.StatusCategory,
			StatusName:       r.StatusName,
			StatusColor:      r.StatusColor,
			AssigneeType:     textPtrFromPG(r.AssigneeType),
			AssigneeID:       uuidPtrFromPG(r.AssigneeID),
			AssigneeName:     r.AssigneeName,
			ParentIssueID:    uuidPtrFromPG(r.ParentIssueID),
			ParentIdentifier: r.ParentIdentifier,
			Stage:            int32PtrFromPG(r.Stage),
			RelationRole:     r.RelationRole,
			UpdatedAt:        r.UpdatedAt.Time,
		}
	}

	for _, assetID := range assetIDs {
		m := grouped[assetID]
		if len(m) == 0 {
			out[assetID] = &LinkedIssueSummary{
				TotalLinkedIssues: 0,
				ActiveIssueCount:  0,
				PrimaryIssue:      nil,
			}
			continue
		}
		refs := make([]LinkedIssueRef, 0, len(m))
		active := 0
		for _, ref := range m {
			if isActiveIssueCategory(ref.StatusCategory) {
				active++
			}
			refs = append(refs, ref)
		}
		slices.SortFunc(refs, compareLinkedIssueRef)
		primary := refs[0]
		out[assetID] = &LinkedIssueSummary{
			TotalLinkedIssues: len(refs),
			ActiveIssueCount:  active,
			PrimaryIssue:      &primary,
		}
	}
	return out, nil
}

// GetWorkflow aggregates bounded bidirectional lineage, linked issues, job/proposal/audit
// activities, and model evaluations for a single asset version in constant SQL round-trips.
func (s *AssetService) GetWorkflow(ctx context.Context, ws, assetID, versionID pgtype.UUID, lineageDepth, activityLimit int32) (AssetWorkflowResponse, error) {
	var resp AssetWorkflowResponse
	if lineageDepth == 0 {
		lineageDepth = 3
	}
	if lineageDepth < 1 || lineageDepth > 5 {
		return resp, assetInvalid("lineage_depth must be between 1 and 5")
	}
	if activityLimit == 0 {
		activityLimit = 50
	}
	if activityLimit < 1 || activityLimit > 100 {
		return resp, assetInvalid("activity_limit must be between 1 and 100")
	}

	// SQL 1: validate asset & target version.
	asset, err := s.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
	if err != nil {
		return resp, err
	}
	var targetVersion db.AssetVersion
	if versionID.Valid {
		targetVersion, err = s.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{
			WorkspaceID: ws, AssetID: assetID, ID: versionID,
		})
	} else {
		vs, lerr := s.Queries.ListAssetVersions(ctx, db.ListAssetVersionsParams{
			WorkspaceID: ws, AssetID: assetID, PageLimit: 1,
		})
		if lerr != nil {
			return resp, lerr
		}
		if len(vs) == 0 {
			return resp, pgx.ErrNoRows
		}
		targetVersion = vs[0]
	}
	if err != nil {
		return resp, err
	}

	resp = AssetWorkflowResponse{
		AssetID:   util.UUIDToString(asset.ID),
		VersionID: util.UUIDToString(targetVersion.ID),
		Lineage: AssetLineageGraph{
			MaxDepth: lineageDepth,
			Nodes:    []LineageNode{},
			Edges:    []LineageEdge{},
		},
		LinkedIssues: []WorkflowLinkedIssue{},
		Activities:   []WorkflowActivityItem{},
		Evaluations:  []AssetEvaluationSummary{},
	}

	// SQL 2: bidirectional cycle-safe recursive lineage (probe depth+1 for truncation detection).
	upRows, err := s.Queries.ListAssetLineageUpstream(ctx, db.ListAssetLineageUpstreamParams{
		WorkspaceID:    ws,
		StartVersionID: targetVersion.ID,
		MaxDepth:       lineageDepth + 1,
	})
	if err != nil {
		return resp, err
	}
	downRows, err := s.Queries.ListAssetLineageDownstream(ctx, db.ListAssetLineageDownstreamParams{
		WorkspaceID:    ws,
		StartVersionID: targetVersion.ID,
		MaxDepth:       lineageDepth + 1,
	})
	if err != nil {
		return resp, err
	}

	type rawEdge struct {
		source pgtype.UUID
		target pgtype.UUID
		kind   string
	}
	nodeDepth := map[pgtype.UUID]int32{
		targetVersion.ID: 0,
	}
	var candidateEdges []rawEdge
	setDepth := func(id pgtype.UUID, d int32) {
		prev, ok := nodeDepth[id]
		if !ok {
			nodeDepth[id] = d
			return
		}
		absPrev := prev
		if absPrev < 0 {
			absPrev = -absPrev
		}
		absD := d
		if absD < 0 {
			absD = -absD
		}
		if absD < absPrev {
			nodeDepth[id] = d
		}
	}
	for _, r := range upRows {
		if r.Depth > lineageDepth {
			resp.Lineage.TruncatedUpstream = true
			continue
		}
		setDepth(r.SourceVersionID, -r.Depth)
		if r.Depth > 1 {
			setDepth(r.TargetVersionID, -(r.Depth - 1))
		}
		candidateEdges = append(candidateEdges, rawEdge{
			source: r.SourceVersionID,
			target: r.TargetVersionID,
			kind:   r.RelationKind,
		})
	}
	for _, r := range downRows {
		if r.Depth > lineageDepth {
			resp.Lineage.TruncatedDownstream = true
			continue
		}
		setDepth(r.TargetVersionID, r.Depth)
		if r.Depth > 1 {
			setDepth(r.SourceVersionID, r.Depth-1)
		}
		candidateEdges = append(candidateEdges, rawEdge{
			source: r.SourceVersionID,
			target: r.TargetVersionID,
			kind:   r.RelationKind,
		})
	}

	candidateVersionIDs := make([]pgtype.UUID, 0, len(nodeDepth))
	for id := range nodeDepth {
		candidateVersionIDs = append(candidateVersionIDs, id)
	}
	versionMetaRows, err := s.Queries.ListAssetVersionsWithAssetsByIDs(ctx, db.ListAssetVersionsWithAssetsByIDsParams{
		WorkspaceID: ws,
		VersionIds:  candidateVersionIDs,
	})
	if err != nil {
		return resp, err
	}
	versionMetaByID := make(map[pgtype.UUID]db.ListAssetVersionsWithAssetsByIDsRow, len(versionMetaRows))
	for _, r := range versionMetaRows {
		versionMetaByID[r.AssetVersion.ID] = r
	}

	// Enforce 12-node hard cap (BFS shortest distance first, then asset updated_at DESC).
	type candidateNode struct {
		id        pgtype.UUID
		depth     int32
		updatedAt time.Time
	}
	others := make([]candidateNode, 0, len(nodeDepth))
	for id, d := range nodeDepth {
		if id == targetVersion.ID {
			continue
		}
		meta, ok := versionMetaByID[id]
		if !ok {
			continue
		}
		others = append(others, candidateNode{
			id:        id,
			depth:     d,
			updatedAt: meta.AssetUpdatedAt.Time,
		})
	}
	slices.SortFunc(others, func(a, b candidateNode) int {
		da, db := a.depth, b.depth
		if da < 0 {
			da = -da
		}
		if db < 0 {
			db = -db
		}
		if da != db {
			if da < db {
				return -1
			}
			return 1
		}
		if !a.updatedAt.Equal(b.updatedAt) {
			if a.updatedAt.After(b.updatedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(util.UUIDToString(b.id), util.UUIDToString(a.id))
	})

	retained := map[pgtype.UUID]bool{targetVersion.ID: true}
	for i, c := range others {
		if i < maxLineageNodes-1 {
			retained[c.id] = true
		} else {
			if c.depth < 0 {
				resp.Lineage.TruncatedUpstream = true
			} else if c.depth > 0 {
				resp.Lineage.TruncatedDownstream = true
			}
		}
	}

	lineageNodes := make([]LineageNode, 0, len(retained))
	retainedAssetIDSet := map[pgtype.UUID]bool{}
	retainedVersionIDs := make([]pgtype.UUID, 0, len(retained))
	for id := range retained {
		meta, ok := versionMetaByID[id]
		if !ok {
			continue
		}
		retainedAssetIDSet[meta.AssetVersion.AssetID] = true
		retainedVersionIDs = append(retainedVersionIDs, id)
		lineageNodes = append(lineageNodes, LineageNode{
			AssetID:      util.UUIDToString(meta.AssetVersion.AssetID),
			VersionID:    util.UUIDToString(meta.AssetVersion.ID),
			AssetName:    meta.AssetName,
			VersionLabel: meta.AssetVersion.Label,
			Kind:         meta.AssetKind,
			NodeKind:     LineageNodeKindAssetVersion,
			Readiness: deriveAssetReadiness(
				meta.AssetArchivedAt.Valid,
				meta.AssetVersion.PublicationStatus,
				meta.AssetVersion.VerificationStatus,
				meta.AssetVersion.ReviewStatus,
			),
			IsCurrent: id == targetVersion.ID,
			Depth:     nodeDepth[id],
		})
	}
	slices.SortFunc(lineageNodes, func(a, b LineageNode) int {
		if a.Depth != b.Depth {
			if a.Depth < b.Depth {
				return -1
			}
			return 1
		}
		return strings.Compare(a.VersionID, b.VersionID)
	})
	resp.Lineage.Nodes = lineageNodes

	// Resolve edge issue attribution for retained lineage target versions.
	retainedAssetIDs := make([]pgtype.UUID, 0, len(retainedAssetIDSet))
	for id := range retainedAssetIDSet {
		retainedAssetIDs = append(retainedAssetIDs, id)
	}
	edgeSourceByTarget := map[pgtype.UUID]db.ListLineageEdgeSourcesByTargetAssetsRow{}
	if len(retainedVersionIDs) > 0 && len(retainedAssetIDs) > 0 {
		edgeSourceRows, err := s.Queries.ListLineageEdgeSourcesByTargetAssets(ctx, db.ListLineageEdgeSourcesByTargetAssetsParams{
			WorkspaceID: ws,
			AssetIds:    retainedAssetIDs,
			VersionIds:  retainedVersionIDs,
		})
		if err != nil {
			return resp, err
		}
		for _, r := range edgeSourceRows {
			if _, exists := edgeSourceByTarget[r.TargetVersionID]; !exists {
				edgeSourceByTarget[r.TargetVersionID] = r
			}
		}
	}

	// SQL 3: constant-count batch queries for locations, import proposals, annotation tasks, data jobs, training jobs.
	locations, err := s.Queries.ListAssetWorkflowLocations(ctx, db.ListAssetWorkflowLocationsParams{
		WorkspaceID: ws, AssetID: assetID,
	})
	if err != nil {
		return resp, err
	}
	proposals, err := s.Queries.ListAssetWorkflowImportProposals(ctx, db.ListAssetWorkflowImportProposalsParams{
		WorkspaceID: ws, ResultAssetID: assetID,
	})
	if err != nil {
		return resp, err
	}
	annotationTasks, err := s.Queries.ListAssetWorkflowAnnotationTasks(ctx, db.ListAssetWorkflowAnnotationTasksParams{
		WorkspaceID: ws, AssetID: assetID,
	})
	if err != nil {
		return resp, err
	}
	dataJobs, err := s.Queries.ListAssetWorkflowDataJobsByAsset(ctx, db.ListAssetWorkflowDataJobsByAssetParams{
		WorkspaceID: ws, ResultAssetID: assetID,
	})
	if err != nil {
		return resp, err
	}
	// Input-side data processing jobs via input:data_processing asset_location bindings.
	inputDataJobIssueIDs := make([]pgtype.UUID, 0)
	seenInputDataIssue := map[pgtype.UUID]bool{}
	for _, loc := range locations {
		if loc.ReferenceID.Valid && loc.Description == "input:data_processing" && !seenInputDataIssue[loc.ReferenceID] {
			seenInputDataIssue[loc.ReferenceID] = true
			inputDataJobIssueIDs = append(inputDataJobIssueIDs, loc.ReferenceID)
		}
	}
	if len(inputDataJobIssueIDs) > 0 {
		extraDataJobs, err := s.Queries.ListAssetWorkflowDataJobsByIssueIDs(ctx, db.ListAssetWorkflowDataJobsByIssueIDsParams{
			WorkspaceID: ws, IssueIds: inputDataJobIssueIDs,
		})
		if err != nil {
			return resp, err
		}
		assetAnnotationTaskIDs := make(map[pgtype.UUID]bool, len(annotationTasks))
		for _, task := range annotationTasks {
			assetAnnotationTaskIDs[task.ID] = true
		}
		seenJob := make(map[pgtype.UUID]bool, len(dataJobs))
		for _, j := range dataJobs {
			seenJob[j.ID] = true
		}
		for _, j := range extraDataJobs {
			if seenJob[j.ID] {
				continue
			}
			if !dataJobTouchesAsset(j, assetID, assetAnnotationTaskIDs) {
				continue
			}
			seenJob[j.ID] = true
			dataJobs = append(dataJobs, j)
		}
	}

	trainingJobs, err := s.Queries.ListAssetWorkflowTrainingJobs(ctx, db.ListAssetWorkflowTrainingJobsParams{
		WorkspaceID: ws, DatasetAssetID: assetID,
	})
	if err != nil {
		return resp, err
	}

	// SQL 4: evaluations (model versions).
	if asset.Kind == "model" {
		evalRows, err := s.Queries.ListAssetWorkflowEvaluations(ctx, db.ListAssetWorkflowEvaluationsParams{
			WorkspaceID: ws, ModelVersionID: targetVersion.ID,
		})
		if err != nil {
			return resp, err
		}
		for _, ev := range evalRows {
			metricsRaw := json.RawMessage(ev.Metrics)
			if len(metricsRaw) == 0 {
				metricsRaw = json.RawMessage(`{}`)
			}
			summary := AssetEvaluationSummary{
				ID:                util.UUIDToString(ev.ID),
				TrainingRunID:     uuidPtrFromPG(ev.TrainingRunID),
				ModelVersionID:    util.UUIDToString(ev.ModelVersionID),
				DatasetVersionID:  uuidPtrFromPG(ev.DatasetVersionID),
				DatasetManifest:   ev.DatasetManifest,
				Split:             ev.Split,
				Protocol:          ev.Protocol,
				CodeSHA256:        ev.CodeSha256,
				EnvironmentSHA256: ev.EnvironmentSha256,
				Device:            ev.Device,
				Metrics:           metricsRaw,
				ContextDigest:     ev.ContextDigest,
				Source:            ev.Source,
				CreatedAt:         ev.CreatedAt.Time,
			}
			resp.Evaluations = append(resp.Evaluations, summary)
		}
		if len(resp.Evaluations) > 0 {
			latest := resp.Evaluations[0]
			resp.LatestEvaluation = &latest
		}
	}

	// SQL 5: milestone audits (limit 20).
	audits, err := s.Queries.ListAssetAudit(ctx, db.ListAssetAuditParams{
		WorkspaceID: ws, AssetID: assetID, PageLimit: 20,
	})
	if err != nil {
		return resp, err
	}

	// Collect all issue IDs (workflow + lineage edges) and output version IDs + actor IDs for batch hydration.
	type issueLinkMeta struct {
		role         string
		sources      map[string]bool
		outputVerIDs map[pgtype.UUID]bool
	}
	linkedIssueMeta := map[pgtype.UUID]*issueLinkMeta{}
	ensureLink := func(issueID pgtype.UUID, role, source string) *issueLinkMeta {
		if !issueID.Valid {
			return nil
		}
		m, ok := linkedIssueMeta[issueID]
		if !ok {
			m = &issueLinkMeta{
				role:         role,
				sources:      map[string]bool{},
				outputVerIDs: map[pgtype.UUID]bool{},
			}
			linkedIssueMeta[issueID] = m
		} else if m.role != "output" && role == "output" {
			m.role = "output"
		}
		if source != "" {
			m.sources[source] = true
		}
		return m
	}

	allIssueIDSet := map[pgtype.UUID]bool{}
	addIssueID := func(id pgtype.UUID) {
		if id.Valid {
			allIssueIDSet[id] = true
		}
	}
	for _, es := range edgeSourceByTarget {
		addIssueID(es.IssueID)
	}

	outputVersionIDSet := map[pgtype.UUID]bool{}
	addOutputVer := func(m *issueLinkMeta, vID pgtype.UUID) {
		if m != nil && vID.Valid {
			m.outputVerIDs[vID] = true
			outputVersionIDSet[vID] = true
		}
	}

	userActorIDSet := map[pgtype.UUID]bool{}
	agentActorIDSet := map[pgtype.UUID]bool{}
	collectActor := func(actorType string, id pgtype.UUID) {
		if !id.Valid {
			return
		}
		switch actorType {
		case "agent":
			agentActorIDSet[id] = true
		default:
			userActorIDSet[id] = true
		}
	}

	for _, loc := range locations {
		if !loc.ReferenceID.Valid {
			continue
		}
		role := "input"
		if strings.HasPrefix(loc.Description, "output:") {
			role = "output"
		}
		ensureLink(loc.ReferenceID, role, "asset_location")
		addIssueID(loc.ReferenceID)
	}
	for _, p := range proposals {
		collectActor(p.CreatedByType, p.CreatedBy)
		if p.IssueID.Valid {
			m := ensureLink(p.IssueID, "output", "asset_import_proposal")
			addIssueID(p.IssueID)
			if p.ResultVersionID.Valid {
				addOutputVer(m, p.ResultVersionID)
			}
		}
	}
	for _, at := range annotationTasks {
		collectActor(at.CreatedByType, at.CreatedBy)
		if at.IssueID.Valid {
			role := "input"
			if at.OutputVersionID.Valid {
				role = "output"
			}
			m := ensureLink(at.IssueID, role, "annotation_task")
			addIssueID(at.IssueID)
			if at.OutputVersionID.Valid {
				addOutputVer(m, at.OutputVersionID)
			}
		}
	}
	for _, dj := range dataJobs {
		collectActor(dj.CreatedByType, dj.CreatedBy)
		if dj.IssueID.Valid {
			role := "input"
			if (dj.ResultAssetID.Valid && dj.ResultAssetID == assetID) || (dj.TargetAssetID.Valid && dj.TargetAssetID == assetID) {
				role = "output"
			}
			m := ensureLink(dj.IssueID, role, "dataset_processing_job")
			addIssueID(dj.IssueID)
			if dj.Status == "succeeded" && dj.ResultVersionID.Valid {
				addOutputVer(m, dj.ResultVersionID)
			}
		}
	}
	for _, tj := range trainingJobs {
		collectActor(tj.CreatedByType, tj.CreatedBy)
		if tj.IssueID.Valid {
			role := "input"
			if tj.OutputAssetID.Valid && tj.OutputAssetID == assetID {
				role = "output"
			}
			m := ensureLink(tj.IssueID, role, "training_job")
			addIssueID(tj.IssueID)
			if tj.Status == "succeeded" && tj.OutputVersionID.Valid {
				addOutputVer(m, tj.OutputVersionID)
			}
		}
	}
	for _, au := range audits {
		collectActor("member", au.ActorID)
	}

	// Batch-hydrate issues.
	issueDetailsByID := map[pgtype.UUID]db.ListIssuesDetailedByIDsRow{}
	if len(allIssueIDSet) > 0 {
		ids := make([]pgtype.UUID, 0, len(allIssueIDSet))
		for id := range allIssueIDSet {
			ids = append(ids, id)
		}
		iRows, err := s.Queries.ListIssuesDetailedByIDs(ctx, db.ListIssuesDetailedByIDsParams{
			WorkspaceID: ws, IssueIds: ids,
		})
		if err != nil {
			return resp, err
		}
		for _, r := range iRows {
			issueDetailsByID[r.IssueID] = r
		}
	}

	// Batch-hydrate output asset versions not already in versionMetaByID.
	missingOutVerIDs := make([]pgtype.UUID, 0)
	for id := range outputVersionIDSet {
		if _, ok := versionMetaByID[id]; !ok {
			missingOutVerIDs = append(missingOutVerIDs, id)
		}
	}
	if len(missingOutVerIDs) > 0 {
		outRows, err := s.Queries.ListAssetVersionsWithAssetsByIDs(ctx, db.ListAssetVersionsWithAssetsByIDsParams{
			WorkspaceID: ws, VersionIds: missingOutVerIDs,
		})
		if err != nil {
			return resp, err
		}
		for _, r := range outRows {
			versionMetaByID[r.AssetVersion.ID] = r
		}
	}

	// Batch-hydrate actor names.
	userNameByID := map[pgtype.UUID]string{}
	if len(userActorIDSet) > 0 {
		uIDs := make([]pgtype.UUID, 0, len(userActorIDSet))
		for id := range userActorIDSet {
			uIDs = append(uIDs, id)
		}
		uRows, err := s.Queries.GetUsersByIDs(ctx, uIDs)
		if err != nil {
			return resp, err
		}
		for _, u := range uRows {
			userNameByID[u.ID] = u.Name
		}
	}
	agentNameByID := map[pgtype.UUID]string{}
	if len(agentActorIDSet) > 0 {
		aIDs := make([]pgtype.UUID, 0, len(agentActorIDSet))
		for id := range agentActorIDSet {
			aIDs = append(aIDs, id)
		}
		aRows, err := s.Queries.ListAgentNamesByIDs(ctx, db.ListAgentNamesByIDsParams{
			WorkspaceID: ws, Ids: aIDs,
		})
		if err != nil {
			return resp, err
		}
		for _, a := range aRows {
			agentNameByID[a.ID] = a.Name
		}
	}
	actorName := func(actorType string, id pgtype.UUID) string {
		if !id.Valid {
			return ""
		}
		if actorType == "agent" {
			return agentNameByID[id]
		}
		return userNameByID[id]
	}

	// Finalize deduplicated lineage edges with issue attribution.
	type edgeKey struct {
		src  pgtype.UUID
		dst  pgtype.UUID
		kind string
	}
	seenEdge := map[edgeKey]bool{}
	for _, ce := range candidateEdges {
		if !retained[ce.source] || !retained[ce.target] {
			continue
		}
		k := edgeKey{src: ce.source, dst: ce.target, kind: ce.kind}
		if seenEdge[k] {
			continue
		}
		seenEdge[k] = true
		edge := LineageEdge{
			SourceVersionID: util.UUIDToString(ce.source),
			TargetVersionID: util.UUIDToString(ce.target),
			RelationKind:    ce.kind,
			ActionKind:      WorkflowActivityKindUnknown,
		}
		if es, ok := edgeSourceByTarget[ce.target]; ok {
			edge.ActionKind = normalizeWorkflowActionKind(es.ActionKind)
			if detail, ok := issueDetailsByID[es.IssueID]; ok {
				idStr := util.UUIDToString(detail.IssueID)
				edge.IssueID = &idStr
				edge.IssueIdentifier = detail.Identifier
				edge.IssueStatus = detail.Status
				edge.IssueStatusCategory = detail.StatusCategory
			}
		}
		resp.Lineage.Edges = append(resp.Lineage.Edges, edge)
	}
	slices.SortFunc(resp.Lineage.Edges, func(a, b LineageEdge) int {
		if c := strings.Compare(a.SourceVersionID, b.SourceVersionID); c != 0 {
			return c
		}
		if c := strings.Compare(a.TargetVersionID, b.TargetVersionID); c != 0 {
			return c
		}
		return strings.Compare(a.RelationKind, b.RelationKind)
	})

	// Build linked_issues (naturally excluding hard-deleted issues missing from issueDetailsByID).
	for issueID, meta := range linkedIssueMeta {
		detail, ok := issueDetailsByID[issueID]
		if !ok {
			continue
		}
		sources := make([]string, 0, len(meta.sources))
		for src := range meta.sources {
			sources = append(sources, src)
		}
		slices.Sort(sources)

		outputAssets := make([]WorkflowOutputAssetRef, 0, len(meta.outputVerIDs))
		for outVerID := range meta.outputVerIDs {
			vm, ok := versionMetaByID[outVerID]
			if !ok {
				continue
			}
			outputAssets = append(outputAssets, WorkflowOutputAssetRef{
				AssetID:      util.UUIDToString(vm.AssetVersion.AssetID),
				VersionID:    util.UUIDToString(vm.AssetVersion.ID),
				AssetName:    vm.AssetName,
				VersionLabel: vm.AssetVersion.Label,
				Kind:         vm.AssetKind,
			})
		}
		slices.SortFunc(outputAssets, func(a, b WorkflowOutputAssetRef) int {
			return strings.Compare(a.VersionID, b.VersionID)
		})

		resp.LinkedIssues = append(resp.LinkedIssues, WorkflowLinkedIssue{
			LinkedIssueRef: LinkedIssueRef{
				ID:               util.UUIDToString(detail.IssueID),
				Identifier:       detail.Identifier,
				Title:            detail.Title,
				Status:           detail.Status,
				StatusCategory:   detail.StatusCategory,
				StatusName:       detail.StatusName,
				StatusColor:      detail.StatusColor,
				AssigneeType:     textPtrFromPG(detail.AssigneeType),
				AssigneeID:       uuidPtrFromPG(detail.AssigneeID),
				AssigneeName:     detail.AssigneeName,
				ParentIssueID:    uuidPtrFromPG(detail.ParentIssueID),
				ParentIdentifier: detail.ParentIdentifier,
				Stage:            int32PtrFromPG(detail.Stage),
				RelationRole:     meta.role,
				UpdatedAt:        detail.UpdatedAt.Time,
			},
			Sources:      sources,
			OutputAssets: outputAssets,
		})
	}
	slices.SortFunc(resp.LinkedIssues, func(a, b WorkflowLinkedIssue) int {
		return compareLinkedIssueRef(a.LinkedIssueRef, b.LinkedIssueRef)
	})

	// Build unified activities timeline.
	issueIdent := func(id pgtype.UUID) (*string, string) {
		if !id.Valid {
			return nil, ""
		}
		if detail, ok := issueDetailsByID[id]; ok {
			s := util.UUIDToString(detail.IssueID)
			return &s, detail.Identifier
		}
		return nil, ""
	}

	activities := make([]WorkflowActivityItem, 0, len(proposals)+len(dataJobs)+len(annotationTasks)+len(trainingJobs)+len(audits))
	for _, p := range proposals {
		iid, ident := issueIdent(p.IssueID)
		meta := map[string]any{
			"proposal_id": util.UUIDToString(p.ID),
		}
		if p.ResultAssetID.Valid {
			meta["result_asset_id"] = util.UUIDToString(p.ResultAssetID)
		}
		if p.ResultVersionID.Valid {
			meta["result_version_id"] = util.UUIDToString(p.ResultVersionID)
		}
		activities = append(activities, WorkflowActivityItem{
			ID:              "import_proposal:" + util.UUIDToString(p.ID),
			Kind:            WorkflowActivityKindImport,
			Status:          p.Status,
			Title:           p.SuggestedName,
			Summary:         p.SourceSummary,
			IssueID:         iid,
			IssueIdentifier: ident,
			VersionID:       uuidPtrFromPG(p.ResultVersionID),
			ActorType:       p.CreatedByType,
			ActorName:       actorName(p.CreatedByType, p.CreatedBy),
			OccurredAt:      p.UpdatedAt.Time,
			Metadata:        meta,
		})
	}
	for _, dj := range dataJobs {
		iid, ident := issueIdent(dj.IssueID)
		verPtr := uuidPtrFromPG(dj.ResultVersionID)
		meta := map[string]any{
			"job_id":   util.UUIDToString(dj.ID),
			"job_type": dj.JobType,
		}
		if dj.ResultAssetID.Valid {
			meta["result_asset_id"] = util.UUIDToString(dj.ResultAssetID)
		}
		if dj.ResultVersionID.Valid {
			meta["result_version_id"] = util.UUIDToString(dj.ResultVersionID)
		}
		summary := dj.ProgressStage
		if dj.ErrorMessage != "" {
			summary = dj.ErrorMessage
		}
		activities = append(activities, WorkflowActivityItem{
			ID:              "data_processing_job:" + util.UUIDToString(dj.ID),
			Kind:            WorkflowActivityKindDataProcessing,
			Status:          dj.Status,
			Title:           dj.Title,
			Summary:         summary,
			IssueID:         iid,
			IssueIdentifier: ident,
			VersionID:       verPtr,
			ActorType:       dj.CreatedByType,
			ActorName:       actorName(dj.CreatedByType, dj.CreatedBy),
			OccurredAt:      dj.UpdatedAt.Time,
			Metadata:        meta,
		})
	}
	for _, at := range annotationTasks {
		iid, ident := issueIdent(at.IssueID)
		verPtr := uuidPtrFromPG(at.OutputVersionID)
		if verPtr == nil {
			verPtr = uuidPtrFromPG(at.VersionID)
		}
		meta := map[string]any{
			"task_id":         util.UUIDToString(at.ID),
			"total_items":     at.TotalItems,
			"completed_items": at.CompletedItems,
			"approved_items":  at.ApprovedItems,
		}
		if at.OutputVersionID.Valid {
			meta["output_version_id"] = util.UUIDToString(at.OutputVersionID)
		}
		activities = append(activities, WorkflowActivityItem{
			ID:              "annotation_task:" + util.UUIDToString(at.ID),
			Kind:            WorkflowActivityKindAnnotation,
			Status:          at.Status,
			Title:           at.Title,
			Summary:         fmt.Sprintf("%d/%d completed (%d approved)", at.CompletedItems, at.TotalItems, at.ApprovedItems),
			IssueID:         iid,
			IssueIdentifier: ident,
			VersionID:       verPtr,
			ActorType:       at.CreatedByType,
			ActorName:       actorName(at.CreatedByType, at.CreatedBy),
			OccurredAt:      at.UpdatedAt.Time,
			Metadata:        meta,
		})
	}
	for _, tj := range trainingJobs {
		iid, ident := issueIdent(tj.IssueID)
		verPtr := uuidPtrFromPG(tj.DatasetVersionID)
		if tj.OutputAssetID.Valid && tj.OutputAssetID == assetID && tj.OutputVersionID.Valid {
			verPtr = uuidPtrFromPG(tj.OutputVersionID)
		}
		meta := map[string]any{
			"job_id": util.UUIDToString(tj.ID),
		}
		if tj.OutputAssetID.Valid {
			meta["output_asset_id"] = util.UUIDToString(tj.OutputAssetID)
		}
		if tj.OutputVersionID.Valid {
			meta["output_version_id"] = util.UUIDToString(tj.OutputVersionID)
		}
		summary := tj.ProgressStage
		if tj.ErrorMessage != "" {
			summary = tj.ErrorMessage
		}
		activities = append(activities, WorkflowActivityItem{
			ID:              "training_job:" + util.UUIDToString(tj.ID),
			Kind:            WorkflowActivityKindTraining,
			Status:          tj.Status,
			Title:           tj.Title,
			Summary:         summary,
			IssueID:         iid,
			IssueIdentifier: ident,
			VersionID:       verPtr,
			ActorType:       tj.CreatedByType,
			ActorName:       actorName(tj.CreatedByType, tj.CreatedBy),
			OccurredAt:      tj.UpdatedAt.Time,
			Metadata:        meta,
		})
	}
	for _, au := range audits {
		if !isMilestoneAuditAction(au.Action) {
			continue
		}
		activities = append(activities, WorkflowActivityItem{
			ID:         "asset_audit:" + util.UUIDToString(au.ID),
			Kind:       WorkflowActivityKindAudit,
			Status:     au.Action,
			Title:      au.Action,
			Summary:    "",
			VersionID:  uuidPtrFromPG(au.VersionID),
			ActorType:  "member",
			ActorName:  actorName("member", au.ActorID),
			OccurredAt: au.CreatedAt.Time,
			Metadata: map[string]any{
				"action": au.Action,
			},
		})
	}

	slices.SortFunc(activities, func(a, b WorkflowActivityItem) int {
		if !a.OccurredAt.Equal(b.OccurredAt) {
			if a.OccurredAt.After(b.OccurredAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(b.ID, a.ID)
	})
	if len(activities) > int(activityLimit) {
		activities = activities[:activityLimit]
	}
	resp.Activities = activities
	return resp, nil
}

func isMilestoneAuditAction(action string) bool {
	switch action {
	case "registered", "version_created", "published", "archived", "verified", "reviewed", "collaboration_issue_created":
		return true
	default:
		return false
	}
}

func normalizeWorkflowActionKind(raw string) string {
	switch raw {
	case WorkflowActivityKindImport,
		WorkflowActivityKindDataProcessing,
		WorkflowActivityKindAnnotation,
		WorkflowActivityKindTraining,
		WorkflowActivityKindEvaluation,
		WorkflowActivityKindConversion,
		WorkflowActivityKindAudit:
		return raw
	default:
		return WorkflowActivityKindUnknown
	}
}

// AssetVersionPair represents an extracted (asset_id, version_id) reference.
type AssetVersionPair struct {
	AssetID   pgtype.UUID
	VersionID pgtype.UUID
}

// ExtractDataProcessingInputRefs parses input asset/version references for a
// dataset_processing_job across merge, augment, clean, and model_preannotate
// (with 3-level fallback for model_preannotate: params -> report.selected_model.candidate -> preview_summary).
func ExtractDataProcessingInputRefs(jobType string, sourceRefsRaw, paramsRaw, previewSummaryRaw, reportRaw []byte) []AssetVersionPair {
	var out []AssetVersionPair
	addPair := func(aStr, vStr string) {
		aID, err := util.ParseUUID(strings.TrimSpace(aStr))
		if err != nil {
			return
		}
		var vID pgtype.UUID
		if strings.TrimSpace(vStr) != "" {
			if parsed, perr := util.ParseUUID(strings.TrimSpace(vStr)); perr == nil {
				vID = parsed
			}
		}
		out = append(out, AssetVersionPair{AssetID: aID, VersionID: vID})
	}

	switch jobType {
	case "merge":
		var payload struct {
			Sources []struct {
				AssetID   string `json:"asset_id"`
				VersionID string `json:"version_id"`
			} `json:"sources"`
		}
		if json.Unmarshal(sourceRefsRaw, &payload) == nil {
			for _, src := range payload.Sources {
				addPair(src.AssetID, src.VersionID)
			}
		}
	case "augment", "clean":
		var payload struct {
			AssetID   string `json:"asset_id"`
			VersionID string `json:"version_id"`
		}
		if json.Unmarshal(sourceRefsRaw, &payload) == nil {
			addPair(payload.AssetID, payload.VersionID)
		}
	case "model_preannotate":
		// 3-level fallback:
		// 1. params.{model_asset_id, model_version_id}
		// 2. report.selected_model.candidate.{asset_id, version_id}
		// 3. preview_summary.{model_asset_id, model_version_id}
		// Parse each level independently; only short-circuit once both assetID and
		// versionID are valid. If an earlier level supplies a valid assetID without
		// a valid versionID, continue to later levels to fill versionID for the
		// matching assetID. Invalid UUID strings never block fallback.
		parsePair := func(aStr, vStr string) (pgtype.UUID, pgtype.UUID) {
			var aID, vID pgtype.UUID
			if trimmed := strings.TrimSpace(aStr); trimmed != "" {
				if parsed, perr := util.ParseUUID(trimmed); perr == nil {
					aID = parsed
				}
			}
			if trimmed := strings.TrimSpace(vStr); trimmed != "" {
				if parsed, perr := util.ParseUUID(trimmed); perr == nil {
					vID = parsed
				}
			}
			return aID, vID
		}

		var resolvedAssetID, resolvedVersionID pgtype.UUID
		mergeLevel := func(aStr, vStr string) bool {
			aID, vID := parsePair(aStr, vStr)
			if !aID.Valid {
				return false
			}
			if !resolvedAssetID.Valid {
				resolvedAssetID = aID
				if vID.Valid {
					resolvedVersionID = vID
					return true
				}
				return false
			}
			if aID == resolvedAssetID && vID.Valid {
				resolvedVersionID = vID
				return true
			}
			return false
		}

		var params struct {
			ModelAssetID   string `json:"model_asset_id"`
			ModelVersionID string `json:"model_version_id"`
		}
		if json.Unmarshal(paramsRaw, &params) == nil {
			if mergeLevel(params.ModelAssetID, params.ModelVersionID) {
				out = append(out, AssetVersionPair{AssetID: resolvedAssetID, VersionID: resolvedVersionID})
				return out
			}
		}
		var report struct {
			SelectedModel struct {
				Candidate struct {
					AssetID   string `json:"asset_id"`
					VersionID string `json:"version_id"`
				} `json:"candidate"`
			} `json:"selected_model"`
		}
		if json.Unmarshal(reportRaw, &report) == nil {
			if mergeLevel(report.SelectedModel.Candidate.AssetID, report.SelectedModel.Candidate.VersionID) {
				out = append(out, AssetVersionPair{AssetID: resolvedAssetID, VersionID: resolvedVersionID})
				return out
			}
		}
		var preview struct {
			ModelAssetID   string `json:"model_asset_id"`
			ModelVersionID string `json:"model_version_id"`
		}
		if json.Unmarshal(previewSummaryRaw, &preview) == nil {
			mergeLevel(preview.ModelAssetID, preview.ModelVersionID)
		}
		if resolvedAssetID.Valid {
			out = append(out, AssetVersionPair{AssetID: resolvedAssetID, VersionID: resolvedVersionID})
		}
	}
	return out
}

func dataJobTouchesAsset(job db.DatasetProcessingJob, assetID pgtype.UUID, assetAnnotationTaskIDs map[pgtype.UUID]bool) bool {
	if (job.ResultAssetID.Valid && job.ResultAssetID == assetID) ||
		(job.TargetAssetID.Valid && job.TargetAssetID == assetID) {
		return true
	}
	for _, pair := range ExtractDataProcessingInputRefs(job.JobType, job.SourceRefs, job.Params, job.PreviewSummary, job.Report) {
		if pair.AssetID.Valid && pair.AssetID == assetID {
			return true
		}
	}
	if job.JobType == DataJobTypeModelPreannotate && job.TargetAnnotationTaskID.Valid && assetAnnotationTaskIDs[job.TargetAnnotationTaskID] {
		return true
	}
	return false
}

// GetIssueAssets aggregates deduplicated input and output assets for a single workspace-scoped issue.
func (s *AssetService) GetIssueAssets(ctx context.Context, issue db.Issue) (IssueLinkedAssetsResponse, error) {
	ws := issue.WorkspaceID
	workspace, err := s.Queries.GetWorkspace(ctx, ws)
	if err != nil {
		return IssueLinkedAssetsResponse{}, err
	}
	resp := IssueLinkedAssetsResponse{
		IssueID:         util.UUIDToString(issue.ID),
		IssueIdentifier: fmt.Sprintf("%s-%d", workspace.IssuePrefix, issue.Number),
		Inputs:          []IssueLinkedAssetItem{},
		Outputs:         []IssueLinkedAssetItem{},
	}

	locations, err := s.Queries.ListIssueAssetLocations(ctx, db.ListIssueAssetLocationsParams{
		WorkspaceID: ws, ReferenceID: issue.ID,
	})
	if err != nil {
		return resp, err
	}
	proposals, err := s.Queries.ListIssueImportProposals(ctx, db.ListIssueImportProposalsParams{
		WorkspaceID: ws, IssueID: issue.ID,
	})
	if err != nil {
		return resp, err
	}
	annotationTasks, err := s.Queries.ListIssueAnnotationTasks(ctx, db.ListIssueAnnotationTasksParams{
		WorkspaceID: ws, IssueID: issue.ID,
	})
	if err != nil {
		return resp, err
	}
	dataJobs, err := s.Queries.ListIssueDataProcessingJobs(ctx, db.ListIssueDataProcessingJobsParams{
		WorkspaceID: ws, IssueID: issue.ID,
	})
	if err != nil {
		return resp, err
	}
	trainingJobs, err := s.Queries.ListIssueTrainingJobs(ctx, db.ListIssueTrainingJobsParams{
		WorkspaceID: ws, IssueID: issue.ID,
	})
	if err != nil {
		return resp, err
	}

	// Collect target_annotation_task_id for model_preannotate jobs so we can include their source dataset version.
	targetTaskIDSet := map[pgtype.UUID]bool{}
	for _, dj := range dataJobs {
		if dj.JobType == "model_preannotate" && dj.TargetAnnotationTaskID.Valid {
			targetTaskIDSet[dj.TargetAnnotationTaskID] = true
		}
	}
	targetTasksByID := map[pgtype.UUID]db.AnnotationTask{}
	if len(targetTaskIDSet) > 0 {
		tIDs := make([]pgtype.UUID, 0, len(targetTaskIDSet))
		for id := range targetTaskIDSet {
			tIDs = append(tIDs, id)
		}
		tRows, err := s.Queries.ListAnnotationTasksByIDs(ctx, db.ListAnnotationTasksByIDsParams{
			WorkspaceID: ws, Ids: tIDs,
		})
		if err != nil {
			return resp, err
		}
		for _, t := range tRows {
			targetTasksByID[t.ID] = t
		}
	}

	type refKey struct {
		assetID   pgtype.UUID
		versionID pgtype.UUID
	}
	type collector struct {
		order   []refKey
		sources map[refKey][]string
		seenSrc map[refKey]map[string]bool
	}
	newCollector := func() *collector {
		return &collector{
			sources: map[refKey][]string{},
			seenSrc: map[refKey]map[string]bool{},
		}
	}
	addRef := func(c *collector, assetID, versionID pgtype.UUID, source string) {
		if !assetID.Valid {
			return
		}
		k := refKey{assetID: assetID, versionID: versionID}
		if _, exists := c.seenSrc[k]; !exists {
			c.order = append(c.order, k)
			c.seenSrc[k] = map[string]bool{}
		}
		if !c.seenSrc[k][source] {
			c.seenSrc[k][source] = true
			c.sources[k] = append(c.sources[k], source)
		}
	}

	inputs := newCollector()
	outputs := newCollector()

	// 1. asset_location
	for _, loc := range locations {
		if strings.HasPrefix(loc.Description, "output:") {
			addRef(outputs, loc.AssetID, loc.VersionID, "asset_location")
		} else {
			addRef(inputs, loc.AssetID, loc.VersionID, "asset_location")
		}
	}
	// 2. asset_import_proposal
	for _, p := range proposals {
		if p.TargetAssetID.Valid && p.Status == "confirmed" {
			addRef(inputs, p.TargetAssetID, pgtype.UUID{}, "asset_import_proposal")
		}
		if p.ResultAssetID.Valid && p.ResultVersionID.Valid {
			addRef(outputs, p.ResultAssetID, p.ResultVersionID, "asset_import_proposal")
		}
	}
	// 3. annotation_task
	for _, at := range annotationTasks {
		addRef(inputs, at.AssetID, at.VersionID, "annotation_task")
		if at.OutputVersionID.Valid {
			addRef(outputs, at.AssetID, at.OutputVersionID, "annotation_task")
		}
	}
	// 4. dataset_processing_job
	for _, dj := range dataJobs {
		for _, pair := range ExtractDataProcessingInputRefs(dj.JobType, dj.SourceRefs, dj.Params, dj.PreviewSummary, dj.Report) {
			addRef(inputs, pair.AssetID, pair.VersionID, "dataset_processing_job")
		}
		if dj.JobType == "model_preannotate" && dj.TargetAnnotationTaskID.Valid {
			if task, ok := targetTasksByID[dj.TargetAnnotationTaskID]; ok {
				addRef(inputs, task.AssetID, task.VersionID, "dataset_processing_job")
			}
		}
		if dj.Status == "succeeded" && dj.ResultAssetID.Valid && dj.ResultVersionID.Valid {
			addRef(outputs, dj.ResultAssetID, dj.ResultVersionID, "dataset_processing_job")
		}
	}
	// 5. training_job
	for _, tj := range trainingJobs {
		addRef(inputs, tj.DatasetAssetID, tj.DatasetVersionID, "training_job")
		if tj.BaseModelAssetID.Valid {
			addRef(inputs, tj.BaseModelAssetID, tj.BaseModelVersionID, "training_job")
		}
		if tj.Status == "succeeded" && tj.OutputAssetID.Valid && tj.OutputVersionID.Valid {
			addRef(outputs, tj.OutputAssetID, tj.OutputVersionID, "training_job")
		}
	}

	// Batch-hydrate asset_version + asset rows (strictly scoped by workspace_id = issue.WorkspaceID).
	versionIDSet := map[pgtype.UUID]bool{}
	assetIDSet := map[pgtype.UUID]bool{}
	for _, c := range []*collector{inputs, outputs} {
		for _, k := range c.order {
			assetIDSet[k.assetID] = true
			if k.versionID.Valid {
				versionIDSet[k.versionID] = true
			}
		}
	}

	versionByID := map[pgtype.UUID]db.ListAssetVersionsWithAssetsByIDsRow{}
	if len(versionIDSet) > 0 {
		vIDs := make([]pgtype.UUID, 0, len(versionIDSet))
		for id := range versionIDSet {
			vIDs = append(vIDs, id)
		}
		vRows, err := s.Queries.ListAssetVersionsWithAssetsByIDs(ctx, db.ListAssetVersionsWithAssetsByIDsParams{
			WorkspaceID: ws, VersionIds: vIDs,
		})
		if err != nil {
			return resp, err
		}
		for _, r := range vRows {
			versionByID[r.AssetVersion.ID] = r
		}
	}

	assetByID := map[pgtype.UUID]db.Asset{}
	if len(assetIDSet) > 0 {
		aIDs := make([]pgtype.UUID, 0, len(assetIDSet))
		for id := range assetIDSet {
			aIDs = append(aIDs, id)
		}
		aRows, err := s.Queries.ListAssetsByIDs(ctx, db.ListAssetsByIDsParams{
			WorkspaceID: ws, AssetIds: aIDs,
		})
		if err != nil {
			return resp, err
		}
		for _, a := range aRows {
			assetByID[a.ID] = a
		}
	}

	buildItems := func(c *collector) []IssueLinkedAssetItem {
		items := make([]IssueLinkedAssetItem, 0, len(c.order))
		for _, k := range c.order {
			item := IssueLinkedAssetItem{
				AssetID: util.UUIDToString(k.assetID),
				Sources: c.sources[k],
			}
			if k.versionID.Valid {
				item.VersionID = util.UUIDToString(k.versionID)
			}
			if vm, ok := versionByID[k.versionID]; ok {
				item.AssetName = vm.AssetName
				item.VersionLabel = vm.AssetVersion.Label
				item.Kind = vm.AssetKind
				item.PublicationStatus = vm.AssetVersion.PublicationStatus
				item.VerificationStatus = vm.AssetVersion.VerificationStatus
				item.ReviewStatus = vm.AssetVersion.ReviewStatus
				if vm.AssetArchivedAt.Valid {
					t := vm.AssetArchivedAt.Time
					item.ArchivedAt = &t
				}
			} else if a, ok := assetByID[k.assetID]; ok {
				item.AssetName = a.Name
				item.Kind = a.Kind
				if a.ArchivedAt.Valid {
					t := a.ArchivedAt.Time
					item.ArchivedAt = &t
				}
			}
			items = append(items, item)
		}
		return items
	}

	resp.Inputs = buildItems(inputs)
	resp.Outputs = buildItems(outputs)
	return resp, nil
}
