package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

type OntologyCandidateFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type OntologyCandidateReview struct {
	ElementID     string   `json:"element_id"`
	ElementDigest string   `json:"element_digest"`
	Reviewed      bool     `json:"reviewed"`
	Evidence      []string `json:"evidence"`
	DecisionIDs   []string `json:"decision_ids"`
	Reason        string   `json:"reason"`
}

type OntologyCandidateIssue struct {
	ID          string `json:"id"`
	ElementID   string `json:"element_id"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	Description string `json:"description"`
	Resolution  string `json:"resolution"`
}

type OntologyCandidateRevisionInput struct {
	ExpectedRevision int32                     `json:"expected_revision"`
	ClientToken      string                    `json:"client_token"`
	Reason           string                    `json:"reason"`
	Artifacts        []OntologyCandidateFile   `json:"artifacts"`
	Reviews          []OntologyCandidateReview `json:"reviews"`
	Issues           []OntologyCandidateIssue  `json:"issues"`
}

type ontologyCandidateDocument struct {
	Artifacts []nuwa.ExtractionArtifact `json:"artifacts"`
	Reviews   []OntologyCandidateReview `json:"reviews"`
	Issues    []OntologyCandidateIssue  `json:"issues"`
}

type OntologyCandidateFinding struct {
	Code      string `json:"code"`
	File      string `json:"file"`
	Path      string `json:"path"`
	ElementID string `json:"element_id"`
	Reference string `json:"reference"`
}

type OntologyCandidateRelation struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

type OntologyCandidateElement struct {
	ID            string                      `json:"id"`
	File          string                      `json:"file"`
	Section       string                      `json:"section"`
	Name          string                      `json:"name"`
	Label         string                      `json:"label"`
	Digest        string                      `json:"digest"`
	Data          map[string]any              `json:"data"`
	Relations     []OntologyCandidateRelation `json:"relations"`
	Capability    string                      `json:"capability"`
	Connector     string                      `json:"connector"`
	CapabilityGap string                      `json:"capability_gap"`
}

type OntologyCandidateRevisionSummary struct {
	Revision  int32  `json:"revision"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
	Reason    string `json:"reason"`
	Digest    string `json:"digest"`
}

type OntologyCandidate struct {
	OntologyCandidateRevisionSummary
	ExtractionID   string                    `json:"extraction_id"`
	WorkspaceID    string                    `json:"workspace_id"`
	BuildID        string                    `json:"build_id"`
	InputDigest    string                    `json:"input_digest"`
	EngineVersion  string                    `json:"engine_version"`
	Metamodel      string                    `json:"metamodel"`
	ParentRevision int32                     `json:"parent_revision"`
	LatestRevision int32                     `json:"latest_revision"`
	Sources        []OntologySourceReference `json:"sources"`
	Decisions      []OntologyDecision        `json:"decisions"`
	ontologyCandidateDocument
	Elements            []OntologyCandidateElement `json:"elements"`
	Findings            []OntologyCandidateFinding `json:"findings"`
	ValidationState     string                     `json:"validation_state"`
	EligibleForG0       bool                       `json:"eligible_for_g0"`
	G0Approved          bool                       `json:"g0_approved"`
	Published           bool                       `json:"published"`
	ExecutionEnabled    bool                       `json:"execution_enabled"`
	EnforcedConstraints []string                   `json:"enforced_constraints"`
}

type OntologyCandidateHistory struct {
	Items      []OntologyCandidateRevisionSummary `json:"items"`
	NextBefore int32                              `json:"next_before"`
}

type OntologyCandidateService struct {
	Queries   *db.Queries
	TxStarter TxStarter
}

// Review uses the saved extraction as its identity and source authority. Each
// revision is append-only; the extraction's artifacts are never edited.
func (s *OntologyCandidateService) context(ctx context.Context, q *db.Queries, ws, id, actor pgtype.UUID, lock bool) (OntologyExtraction, []nuwa.ExtractionSource, error) {
	member, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: actor})
	if err != nil {
		return OntologyExtraction{}, nil, err
	}
	var row db.OntologyExtraction
	if lock {
		row, err = q.LockOntologyExtraction(ctx, db.LockOntologyExtractionParams{WorkspaceID: ws, ID: id})
	} else {
		row, err = q.GetOntologyExtraction(ctx, db.GetOntologyExtractionParams{WorkspaceID: ws, ID: id})
	}
	if err != nil {
		return OntologyExtraction{}, nil, err
	}
	extraction, err := extractionDTO(row)
	if err != nil {
		return extraction, nil, err
	}
	sources, err := (&OntologyExtractionService{Queries: q, TxStarter: s.TxStarter}).SourcesForAccess(ctx, ws, extraction.Sources, member.Role == "owner" || member.Role == "admin")
	if err != nil {
		return extraction, nil, err
	}
	if extraction.State != "candidate_ready" {
		return extraction, nil, ErrOntologyExtractionConflict
	}
	return extraction, sources, nil
}

func candidateDigest(extraction OntologyExtraction, parent int32, reason string, document ontologyCandidateDocument) string {
	return extractionDigest(struct {
		Extraction, Build, Input string
		Parent                   int32
		Reason                   string
		Document                 ontologyCandidateDocument
	}{extraction.ID, extraction.BuildID, extraction.InputDigest, parent, reason, document})
}

func candidateView(extraction OntologyExtraction, sources []nuwa.ExtractionSource, row db.OntologyCandidateRevision, latest int32) (OntologyCandidate, error) {
	var document ontologyCandidateDocument
	if json.Unmarshal(row.Document, &document) != nil || candidateDigest(extraction, row.Revision-1, row.Reason, document) != row.Digest {
		return OntologyCandidate{}, ErrOntologyExtractionInvalid
	}
	elements, findings := validateOntologyCandidate(extraction, sources, document)
	state := "valid"
	if len(findings) > 0 {
		state = "blocked"
	}
	return OntologyCandidate{
		OntologyCandidateRevisionSummary: OntologyCandidateRevisionSummary{row.Revision, row.CreatedBy.String(), row.CreatedAt.Time.Format(time.RFC3339Nano), row.Reason, row.Digest},
		ExtractionID:                     extraction.ID, WorkspaceID: extraction.WorkspaceID, BuildID: extraction.BuildID, InputDigest: extraction.InputDigest,
		EngineVersion: extraction.EngineVersion, Metamodel: extraction.Metamodel, ParentRevision: row.Revision - 1, LatestRevision: latest,
		Sources: extraction.Sources, Decisions: extraction.Decisions, ontologyCandidateDocument: document,
		Elements: elements, Findings: findings, ValidationState: state, EligibleForG0: state == "valid" && row.Revision == latest,
		EnforcedConstraints: []string{"source_access", "revision_match", "validation_gate"},
	}, nil
}

func (s *OntologyCandidateService) Get(ctx context.Context, ws, id, actor pgtype.UUID, revision int32) (*OntologyCandidate, error) {
	extraction, sources, err := s.context(ctx, s.Queries, ws, id, actor, false)
	if err != nil {
		return nil, err
	}
	latest, err := s.Queries.GetLatestOntologyCandidateRevision(ctx, db.GetLatestOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id})
	if errors.Is(err, pgx.ErrNoRows) && revision == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row := latest
	if revision > 0 {
		row, err = s.Queries.GetOntologyCandidateRevision(ctx, db.GetOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id, Revision: revision})
	}
	if err != nil {
		return nil, err
	}
	view, err := candidateView(extraction, sources, row, latest.Revision)
	return &view, err
}

func (s *OntologyCandidateService) Create(ctx context.Context, ws, id, actor pgtype.UUID) (OntologyCandidate, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return OntologyCandidate{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Queries.WithTx(tx)
	extraction, sources, err := s.context(ctx, q, ws, id, actor, true)
	if err != nil {
		return OntologyCandidate{}, err
	}
	row, err := q.GetLatestOntologyCandidateRevision(ctx, db.GetLatestOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		document := ontologyCandidateDocument{Artifacts: append([]nuwa.ExtractionArtifact{}, extraction.Artifacts...), Reviews: []OntologyCandidateReview{}, Issues: []OntologyCandidateIssue{}}
		sort.Slice(document.Artifacts, func(i, j int) bool { return document.Artifacts[i].Name < document.Artifacts[j].Name })
		raw, _ := json.Marshal(document)
		reason := "Imported immutable extraction candidate."
		row, err = q.CreateOntologyCandidateRevision(ctx, db.CreateOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id, Revision: 1, ClientToken: pgtype.UUID{Bytes: uuid.New(), Valid: true}, CreatedBy: actor, Reason: reason, Digest: candidateDigest(extraction, 0, reason, document), Document: raw})
	}
	if err != nil {
		return OntologyCandidate{}, err
	}
	view, err := candidateView(extraction, sources, row, row.Revision)
	if err != nil {
		return view, err
	}
	return view, tx.Commit(ctx)
}

func candidateInputDocument(input OntologyCandidateRevisionInput) (ontologyCandidateDocument, error) {
	document := ontologyCandidateDocument{Artifacts: []nuwa.ExtractionArtifact{}, Reviews: input.Reviews, Issues: input.Issues}
	if input.ExpectedRevision < 1 || input.ExpectedRevision >= math.MaxInt32-1 || len(strings.TrimSpace(input.Reason)) == 0 || len(input.Reason) > 4000 || len(input.Artifacts) != 9 || len(input.Reviews) > 4096 || len(input.Issues) > 512 {
		return document, ErrOntologyExtractionInvalid
	}
	if document.Reviews == nil {
		document.Reviews = []OntologyCandidateReview{}
	}
	if document.Issues == nil {
		document.Issues = []OntologyCandidateIssue{}
	}
	total := 0
	seen := map[string]bool{}
	for _, file := range input.Artifacts {
		total += len(file.Content)
		if !candidateFileKnown(file.Name) || seen[file.Name] || total > 4<<20 || !utf8.ValidString(file.Content) || strings.ContainsRune(file.Content, '\x00') {
			return document, ErrOntologyExtractionInvalid
		}
		seen[file.Name] = true
		document.Artifacts = append(document.Artifacts, nuwa.ExtractionArtifact{Name: file.Name, Content: file.Content, SHA256: contentHash(file.Content)})
	}
	sort.Slice(document.Artifacts, func(i, j int) bool { return document.Artifacts[i].Name < document.Artifacts[j].Name })
	seen = map[string]bool{}
	for i := range document.Reviews {
		review := &document.Reviews[i]
		if review.ElementID == "" || len(review.ElementID) > 400 || seen[review.ElementID] || !validSHA256(review.ElementDigest) || len(review.Reason) > 4000 || len(review.Evidence) > 16 || len(review.DecisionIDs) > 100 {
			return document, ErrOntologyExtractionInvalid
		}
		seen[review.ElementID] = true
		if review.Evidence == nil {
			review.Evidence = []string{}
		}
		if review.DecisionIDs == nil {
			review.DecisionIDs = []string{}
		}
		for _, value := range append(append([]string{}, review.Evidence...), review.DecisionIDs...) {
			if len(value) > 500 {
				return document, ErrOntologyExtractionInvalid
			}
		}
	}
	sort.Slice(document.Reviews, func(i, j int) bool { return document.Reviews[i].ElementID < document.Reviews[j].ElementID })
	seen = map[string]bool{}
	for _, issue := range document.Issues {
		if issue.ID == "" || len(issue.ID) > 100 || seen[issue.ID] || len(issue.ElementID) > 400 || (issue.Kind != "conflict" && issue.Kind != "gap") || (issue.State != "open" && issue.State != "resolved") || strings.TrimSpace(issue.Description) == "" || len(issue.Description) > 4000 || len(issue.Resolution) > 4000 || issue.State == "resolved" && strings.TrimSpace(issue.Resolution) == "" {
			return document, ErrOntologyExtractionInvalid
		}
		seen[issue.ID] = true
	}
	return document, nil
}

func (s *OntologyCandidateService) Revise(ctx context.Context, ws, id, actor pgtype.UUID, input OntologyCandidateRevisionInput) (OntologyCandidate, error) {
	token, err := util.ParseUUID(input.ClientToken)
	if err != nil {
		return OntologyCandidate{}, ErrOntologyExtractionInvalid
	}
	document, err := candidateInputDocument(input)
	if err != nil {
		return OntologyCandidate{}, err
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return OntologyCandidate{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Queries.WithTx(tx)
	extraction, sources, err := s.context(ctx, q, ws, id, actor, true)
	if err != nil {
		return OntologyCandidate{}, err
	}
	latest, err := q.GetLatestOntologyCandidateRevision(ctx, db.GetLatestOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id})
	if err != nil {
		return OntologyCandidate{}, err
	}
	reason := strings.TrimSpace(input.Reason)
	digest := candidateDigest(extraction, input.ExpectedRevision, reason, document)
	row, err := q.FindOntologyCandidateRevisionRetry(ctx, db.FindOntologyCandidateRevisionRetryParams{WorkspaceID: ws, ExtractionID: id, ClientToken: token})
	if err == nil {
		if row.CreatedBy != actor || row.Digest != digest || row.Revision != input.ExpectedRevision+1 {
			return OntologyCandidate{}, ErrOntologyExtractionConflict
		}
	} else if errors.Is(err, pgx.ErrNoRows) {
		if latest.Revision != input.ExpectedRevision {
			return OntologyCandidate{}, ErrOntologyExtractionConflict
		}
		var previous ontologyCandidateDocument
		if json.Unmarshal(latest.Document, &previous) != nil {
			return OntologyCandidate{}, ErrOntologyExtractionInvalid
		}
		issueIDs := make(map[string]bool, len(document.Issues))
		for _, issue := range document.Issues {
			issueIDs[issue.ID] = true
		}
		for _, issue := range previous.Issues {
			if !issueIDs[issue.ID] {
				return OntologyCandidate{}, ErrOntologyExtractionInvalid
			}
		}
		raw, _ := json.Marshal(document)
		row, err = q.CreateOntologyCandidateRevision(ctx, db.CreateOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id, Revision: latest.Revision + 1, ClientToken: token, CreatedBy: actor, Reason: reason, Digest: digest, Document: raw})
	}
	if err != nil {
		return OntologyCandidate{}, err
	}
	if row.Revision > latest.Revision {
		latest = row
	}
	view, err := candidateView(extraction, sources, row, latest.Revision)
	if err != nil {
		return view, err
	}
	return view, tx.Commit(ctx)
}

func (s *OntologyCandidateService) History(ctx context.Context, ws, id, actor pgtype.UUID, before, limit int32) (OntologyCandidateHistory, error) {
	page := OntologyCandidateHistory{Items: []OntologyCandidateRevisionSummary{}}
	if _, _, err := s.context(ctx, s.Queries, ws, id, actor, false); err != nil {
		return page, err
	}
	rows, err := s.Queries.ListOntologyCandidateRevisions(ctx, db.ListOntologyCandidateRevisionsParams{WorkspaceID: ws, ExtractionID: id, Revision: before, Limit: limit + 1})
	if err != nil {
		return page, err
	}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		page.NextBefore = rows[len(rows)-1].Revision
	}
	for _, row := range rows {
		page.Items = append(page.Items, OntologyCandidateRevisionSummary{row.Revision, row.CreatedBy.String(), row.CreatedAt.Time.Format(time.RFC3339Nano), row.Reason, row.Digest})
	}
	return page, nil
}
