package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const ontologyConsumerContract = "multica-ontology-definitions/v1"

type OntologyDefinitionChange struct {
	Kind   string                    `json:"kind"`
	Name   string                    `json:"name"`
	File   string                    `json:"file"`
	Before *OntologyCandidateElement `json:"before"`
	After  *OntologyCandidateElement `json:"after"`
}
type ontologyPublicationBasis struct {
	Candidate              OntologyCandidate                `json:"candidate"`
	BaseVersion            int32                            `json:"base_version"`
	Changes                []OntologyDefinitionChange       `json:"changes"`
	SourceSnapshots        []OntologySourceMaterialRevision `json:"source_snapshots"`
	ConsumerContract       string                           `json:"consumer_contract"`
	ConsumerContractDigest string                           `json:"consumer_contract_digest"`
}
type OntologyPublicationRequest struct {
	ExpectedRevision int32  `json:"expected_revision"`
	CandidateDigest  string `json:"candidate_digest"`
	BaseVersion      int32  `json:"base_version"`
	ClientToken      string `json:"client_token"`
}
type OntologyPublicationReview struct {
	ID                 string                     `json:"id"`
	WorkspaceID        string                     `json:"workspace_id"`
	ExtractionID       string                     `json:"extraction_id"`
	Checkpoint         string                     `json:"checkpoint"`
	Action             string                     `json:"action"`
	ContentDigest      string                     `json:"content_digest"`
	OntologyVersion    string                     `json:"ontology_version"`
	ConnectorVersions  []string                   `json:"connector_versions"`
	TargetState        string                     `json:"target_state"`
	Scope              map[string]string          `json:"scope"`
	OperationID        string                     `json:"operation_id"`
	RequestedBy        string                     `json:"requested_by"`
	PolicyRevision     int32                      `json:"policy_revision"`
	CandidateRevision  int32                      `json:"candidate_revision"`
	CandidateDigest    string                     `json:"candidate_digest"`
	BaseVersion        int32                      `json:"base_version"`
	Changes            []OntologyDefinitionChange `json:"changes"`
	State              string                     `json:"state"`
	CanDecide          bool                       `json:"can_decide"`
	WaitingForReviewer bool                       `json:"waiting_for_reviewer"`
	ExpiresAt          string                     `json:"expires_at"`
	Events             []StageReviewEvent         `json:"events"`
}
type OntologyPublication struct {
	Name                   string                     `json:"name"`
	WorkspaceID            string                     `json:"workspace_id"`
	ExtractionID           string                     `json:"extraction_id"`
	Version                int32                      `json:"version"`
	ReviewID               string                     `json:"review_id"`
	CandidateDigest        string                     `json:"candidate_digest"`
	ContentDigest          string                     `json:"content_digest"`
	CandidateRevision      int32                      `json:"candidate_revision"`
	BaseVersion            int32                      `json:"base_version"`
	InputDigest            string                     `json:"input_digest"`
	BuildID                string                     `json:"build_id"`
	EngineVersion          string                     `json:"engine_version"`
	Metamodel              string                     `json:"metamodel"`
	ConsumerContract       string                     `json:"consumer_contract"`
	ConsumerContractDigest string                     `json:"consumer_contract_digest"`
	ConnectorVersions      []string                   `json:"connector_versions"`
	Sources                []OntologySourceReference  `json:"sources"`
	Artifacts              []OntologyCandidateFile    `json:"artifacts"`
	Elements               []OntologyCandidateElement `json:"elements"`
	Changes                []OntologyDefinitionChange `json:"changes"`
	PublishedBy            string                     `json:"published_by"`
	PublishedAt            string                     `json:"published_at"`
	ReviewState            string                     `json:"review_state"`
	Valid                  bool                       `json:"valid"`
	ExecutionEnabled       bool                       `json:"execution_enabled"`
}
type OntologyPublicationService struct {
	Queries   *db.Queries
	TxStarter TxStarter
}

func (s *OntologyPublicationService) reviews() *StageReviewService {
	return &StageReviewService{Queries: s.Queries, TxStarter: s.TxStarter}
}
func (s *OntologyPublicationService) begin(ctx context.Context, ws, actor pgtype.UUID) (pgx.Tx, *db.Queries, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	q := s.Queries.WithTx(tx)
	if _, err = q.LockStageReviewWorkspace(ctx, ws); err == nil {
		_, err = q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor})
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, nil, err
	}
	return tx, q, nil
}
func (s *OntologyPublicationService) candidate(ctx context.Context, q *db.Queries, ws, id, actor pgtype.UUID) (OntologyCandidate, []OntologySourceMaterialRevision, error) {
	candidateService := OntologyCandidateService{Queries: q, TxStarter: s.TxStarter}
	extraction, sources, err := candidateService.context(ctx, q, ws, id, actor, true)
	if err != nil {
		return OntologyCandidate{}, nil, err
	}
	ids := []pgtype.UUID{}
	for _, ref := range extraction.Sources {
		sourceID, e := util.ParseUUID(ref.MaterialID)
		if e != nil {
			return OntologyCandidate{}, nil, e
		}
		ids = append(ids, sourceID)
	}
	if _, err = q.LockOntologyPublicationSources(ctx, db.LockOntologyPublicationSourcesParams{WorkspaceID: ws, Ids: ids}); err != nil {
		return OntologyCandidate{}, nil, err
	}
	// Re-read after source locks so a concurrent scope change cannot race approval.
	extraction, sources, err = candidateService.context(ctx, q, ws, id, actor, true)
	if err != nil {
		return OntologyCandidate{}, nil, err
	}
	row, err := q.GetLatestOntologyCandidateRevision(ctx, db.GetLatestOntologyCandidateRevisionParams{WorkspaceID: ws, ExtractionID: id})
	if err != nil {
		return OntologyCandidate{}, nil, err
	}
	view, err := candidateView(extraction, sources, row, row.Revision)
	if err != nil {
		return view, nil, err
	}
	snapshots := []OntologySourceMaterialRevision{}
	materials := OntologySourceMaterialService{Queries: q}
	for _, ref := range view.Sources {
		sourceID, parseErr := util.ParseUUID(ref.MaterialID)
		if parseErr != nil {
			return view, nil, ErrOntologyExtractionInvalid
		}
		snapshot, e := materials.GetRevision(ctx, ws, sourceID, ref.Revision)
		if e != nil {
			return view, nil, e
		}
		snapshots = append(snapshots, snapshot)
	}
	return view, snapshots, nil
}
func publicationChanges(before, after []OntologyCandidateElement) []OntologyDefinitionChange {
	changes := []OntologyDefinitionChange{}
	old := map[string]OntologyCandidateElement{}
	key := func(e OntologyCandidateElement) string { return e.File + "/" + e.Section + "/" + e.Name }
	for _, e := range before {
		old[key(e)] = e
	}
	for _, e := range after {
		previous, exists := old[key(e)]
		delete(old, key(e))
		if !exists {
			value := e
			changes = append(changes, OntologyDefinitionChange{Kind: "added", Name: e.Name, File: e.File, After: &value})
		} else if previous.Digest != e.Digest || previous.Capability != e.Capability || previous.Connector != e.Connector {
			value := e
			changes = append(changes, OntologyDefinitionChange{Kind: "changed", Name: e.Name, File: e.File, Before: &previous, After: &value})
		}
	}
	for _, e := range before {
		if _, ok := old[key(e)]; ok {
			value := e
			changes = append(changes, OntologyDefinitionChange{Kind: "removed", Name: e.Name, File: e.File, Before: &value})
		}
	}
	return changes
}
func readPublicationBasis(raw []byte) (ontologyPublicationBasis, error) {
	var b ontologyPublicationBasis
	err := json.Unmarshal(raw, &b)
	if err == nil && (b.ConsumerContract != ontologyConsumerContract || b.ConsumerContractDigest != contentHash(ontologyConsumerContract)) {
		err = ErrOntologyExtractionInvalid
	}
	return b, err
}
func (s *OntologyPublicationService) Request(ctx context.Context, ws, id, actor pgtype.UUID, input OntologyPublicationRequest) (OntologyPublicationReview, error) {
	operation, err := util.ParseUUID(input.ClientToken)
	if err != nil || input.ExpectedRevision < 1 || input.BaseVersion < 0 {
		return OntologyPublicationReview{}, ErrOntologyExtractionInvalid
	}
	tx, q, err := s.begin(ctx, ws, actor)
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	candidate, snapshots, err := s.candidate(ctx, q, ws, id, actor)
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	if !candidate.EligibleForG0 || candidate.Revision != input.ExpectedRevision || candidate.Digest != input.CandidateDigest {
		return OntologyPublicationReview{}, ErrOntologyExtractionConflict
	}
	retry, e := q.FindStageReviewOperation(ctx, db.FindStageReviewOperationParams{WorkspaceID: ws, OperationID: operation})
	if e == nil {
		b, be := readPublicationBasis(retry.Document)
		if be != nil {
			return OntologyPublicationReview{}, be
		}
		if retry.SubjectID != id || retry.RequestedBy != actor || b.Candidate.Digest != input.CandidateDigest || b.BaseVersion != input.BaseVersion {
			return OntologyPublicationReview{}, ErrOntologyExtractionConflict
		}
		v, ve := s.reviewView(ctx, q, retry, actor, true)
		if ve != nil {
			return v, ve
		}
		return v, tx.Commit(ctx)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return OntologyPublicationReview{}, e
	}
	base := int32(0)
	before := []OntologyCandidateElement{}
	latest, e := q.LatestOntologyPublication(ctx, db.LatestOntologyPublicationParams{WorkspaceID: ws, ExtractionID: id})
	if e == nil {
		base = latest.Version
		b, be := readPublicationBasis(latest.Document)
		if be != nil {
			return OntologyPublicationReview{}, be
		}
		before = b.Candidate.Elements
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return OntologyPublicationReview{}, e
	}
	if base != input.BaseVersion || base == math.MaxInt32 {
		return OntologyPublicationReview{}, ErrOntologyExtractionConflict
	}
	policy, err := s.reviews().policy(ctx, q, ws, "G0")
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	basis := ontologyPublicationBasis{Candidate: candidate, BaseVersion: base, Changes: publicationChanges(before, candidate.Elements), SourceSnapshots: snapshots, ConsumerContract: ontologyConsumerContract, ConsumerContractDigest: contentHash(ontologyConsumerContract)}
	document, _ := json.Marshal(basis)
	scope, _ := json.Marshal(map[string]string{"workspace_id": ws.String(), "extraction_id": id.String(), "sharing": "definitions_only"})
	row, err := q.CreateStageReview(ctx, db.CreateStageReviewParams{WorkspaceID: ws, ID: newReviewUUID(), OperationID: operation, Checkpoint: "G0", SubjectType: "ontology", SubjectID: id, Action: "publish", ContentDigest: extractionDigest(basis), OntologyVersion: candidate.Digest, ConnectorVersions: []byte("[]"), TargetState: "published", Scope: scope, PolicyRevision: policy.Revision, RequestedBy: actor, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(30 * 24 * time.Hour), Valid: true}, Document: document})
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	if _, err = appendStageEvent(ctx, q, row, 1, actor, newReviewUUID(), "human", "pending", "Requested review of the fixed candidate and publication impact."); err != nil {
		return OntologyPublicationReview{}, err
	}
	view, err := s.reviewView(ctx, q, row, actor, true)
	if err != nil {
		return view, err
	}
	return view, tx.Commit(ctx)
}
func (s *OntologyPublicationService) reviewView(ctx context.Context, q *db.Queries, row db.StageReview, actor pgtype.UUID, current bool) (OntologyPublicationReview, error) {
	b, err := readPublicationBasis(row.Document)
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	if extractionDigest(b) != row.ContentDigest {
		return OntologyPublicationReview{}, ErrOntologyExtractionInvalid
	}
	events, policy, err := s.reviews().refresh(ctx, q, row, current, actor)
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	eligible := []string{}
	for _, raw := range policy.EligibleIDs {
		reviewerID, parseErr := util.ParseUUID(raw)
		if parseErr != nil {
			return OntologyPublicationReview{}, ErrOntologyExtractionInvalid
		}
		reviewer, e := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: row.WorkspaceID, UserID: reviewerID})
		if e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				continue
			}
			return OntologyPublicationReview{}, e
		}
		if _, e = (&OntologyExtractionService{Queries: q}).SourcesForAccess(ctx, row.WorkspaceID, b.Candidate.Sources, reviewer.Role == "owner" || reviewer.Role == "admin"); e == nil {
			eligible = append(eligible, raw)
		} else if !errors.Is(e, pgx.ErrNoRows) && !errors.Is(e, ErrOntologyExtractionConflict) {
			return OntologyPublicationReview{}, e
		}
	}
	policy.EligibleIDs = eligible

	v := OntologyPublicationReview{ID: row.ID.String(), WorkspaceID: row.WorkspaceID.String(), ExtractionID: row.SubjectID.String(), Checkpoint: row.Checkpoint, Action: row.Action, ContentDigest: row.ContentDigest, OntologyVersion: row.OntologyVersion, ConnectorVersions: []string{}, TargetState: row.TargetState, OperationID: row.OperationID.String(), RequestedBy: row.RequestedBy.String(), PolicyRevision: row.PolicyRevision, CandidateRevision: b.Candidate.Revision, CandidateDigest: b.Candidate.Digest, BaseVersion: b.BaseVersion, Changes: b.Changes, State: events[len(events)-1].State, ExpiresAt: row.ExpiresAt.Time.Format(time.RFC3339Nano), Events: []StageReviewEvent{}, WaitingForReviewer: len(policy.EligibleIDs) == 0}
	_ = json.Unmarshal(row.Scope, &v.Scope)
	v.CanDecide = slices.Contains(policy.EligibleIDs, actor.String()) && (v.State == "pending" || v.State == "approved")
	for _, e := range events {
		v.Events = append(v.Events, stageEvent(e))
	}
	return v, nil
}
func (s *OntologyPublicationService) current(ctx context.Context, q *db.Queries, row db.StageReview, candidate OntologyCandidate) (bool, error) {
	b, err := readPublicationBasis(row.Document)
	if err != nil {
		return false, err
	}
	latest, err := q.LatestOntologyPublication(ctx, db.LatestOntologyPublicationParams{WorkspaceID: row.WorkspaceID, ExtractionID: row.SubjectID})
	base := int32(0)
	if err == nil {
		base = latest.Version
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return b.BaseVersion == base && b.Candidate.Revision == candidate.Revision && b.Candidate.Digest == candidate.Digest && candidate.EligibleForG0, nil
}
func (s *OntologyPublicationService) Decide(ctx context.Context, ws, id, reviewID, actor pgtype.UUID, input StageReviewDecision) (OntologyPublicationReview, error) {
	tx, q, err := s.begin(ctx, ws, actor)
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: ws, ID: reviewID})
	if err != nil {
		return OntologyPublicationReview{}, err
	}
	if row.SubjectType != "ontology" || row.SubjectID != id || row.Checkpoint != "G0" {
		return OntologyPublicationReview{}, pgx.ErrNoRows
	}
	current := false
	if input.Action != "revoke" {
		candidate, _, candidateErr := s.candidate(ctx, q, ws, id, actor)
		if candidateErr != nil {
			return OntologyPublicationReview{}, candidateErr
		}
		current, err = s.current(ctx, q, row, candidate)
		if err != nil {
			return OntologyPublicationReview{}, err
		}
	}
	event, err := s.reviews().decide(ctx, q, row, actor, input, current)
	if err != nil {
		if errors.Is(err, ErrOntologyExtractionConflict) {
			if commitErr := tx.Commit(ctx); commitErr != nil {
				return OntologyPublicationReview{}, commitErr
			}
		}
		return OntologyPublicationReview{}, err
	}
	if event.State == "approved" {
		basis, e := readPublicationBasis(row.Document)
		if e != nil {
			return OntologyPublicationReview{}, e
		}
		existing, e := q.GetOntologyPublication(ctx, db.GetOntologyPublicationParams{WorkspaceID: ws, ExtractionID: id, Version: basis.BaseVersion + 1})
		if errors.Is(e, pgx.ErrNoRows) {
			_, err = q.CreateOntologyPublication(ctx, db.CreateOntologyPublicationParams{WorkspaceID: ws, ExtractionID: id, Version: basis.BaseVersion + 1, ReviewID: row.ID, CandidateDigest: basis.Candidate.Digest, Document: row.Document, PublishedBy: actor})
		} else if e != nil {
			err = e
		} else if existing.ReviewID != row.ID {
			err = ErrOntologyExtractionConflict
		}
		if err != nil {
			return OntologyPublicationReview{}, err
		}
	}
	view, err := s.reviewView(ctx, q, row, actor, current)
	if err != nil {
		return view, err
	}
	return view, tx.Commit(ctx)
}
func (s *OntologyPublicationService) Reviews(ctx context.Context, ws, id, actor pgtype.UUID, before time.Time, beforeID pgtype.UUID) ([]OntologyPublicationReview, error) {
	tx, q, err := s.begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	candidate, _, err := s.candidate(ctx, q, ws, id, actor)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListStageReviews(ctx, db.ListStageReviewsParams{WorkspaceID: ws, SubjectType: "ontology", SubjectID: id, BeforeTime: pgtype.Timestamptz{Time: before, Valid: true}, BeforeID: beforeID, Limit: 26})
	if err != nil {
		return nil, err
	}
	result := []OntologyPublicationReview{}
	for _, row := range rows {
		current, e := s.current(ctx, q, row, candidate)
		if e != nil {
			return nil, e
		}
		v, e := s.reviewView(ctx, q, row, actor, current)
		if e != nil {
			return nil, e
		}
		result = append(result, v)
	}
	return result, tx.Commit(ctx)
}

// publicationView deliberately omits review prose, extraction answers and source
// text. Sharing definitions never grants source, data or credential access.
func (s *OntologyPublicationService) publicationView(ctx context.Context, q *db.Queries, row db.OntologyPublication, actor pgtype.UUID) (OntologyPublication, error) {
	b, err := readPublicationBasis(row.Document)
	if err != nil {
		return OntologyPublication{}, err
	}
	review, err := q.GetStageReview(ctx, db.GetStageReviewParams{WorkspaceID: row.WorkspaceID, ID: row.ReviewID})
	if err != nil {
		return OntologyPublication{}, err
	}
	if extractionDigest(b) != review.ContentDigest || row.CandidateDigest != b.Candidate.Digest {
		return OntologyPublication{}, ErrOntologyExtractionInvalid
	}
	events, _, err := s.reviews().refresh(ctx, q, review, true, actor)
	if err != nil {
		return OntologyPublication{}, err
	}
	state := events[len(events)-1].State
	if state == "approved" {
		approver := events[len(events)-1].ActorID
		member, e := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: row.WorkspaceID, UserID: approver})
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return OntologyPublication{}, e
		}
		ids := []pgtype.UUID{}
		for _, ref := range b.Candidate.Sources {
			sourceID, parseErr := util.ParseUUID(ref.MaterialID)
			if parseErr != nil {
				return OntologyPublication{}, ErrOntologyExtractionInvalid
			}
			ids = append(ids, sourceID)
		}
		if _, e = q.LockOntologyPublicationSources(ctx, db.LockOntologyPublicationSourcesParams{WorkspaceID: row.WorkspaceID, Ids: ids}); e != nil {
			return OntologyPublication{}, e
		}
		_, e = (&OntologyExtractionService{Queries: q}).SourcesForAccess(ctx, row.WorkspaceID, b.Candidate.Sources, member.Role == "owner" || member.Role == "admin")
		if e != nil {
			if !errors.Is(e, pgx.ErrNoRows) && !errors.Is(e, ErrOntologyExtractionConflict) && !errors.Is(e, ErrOntologySourceMaterialInvalid) {
				return OntologyPublication{}, e
			}
			state = "invalidated"
			if _, e = appendStageEvent(ctx, q, review, events[len(events)-1].Sequence+1, actor, newReviewUUID(), "system", state, "The approving reviewer's source evidence is no longer authorized or valid."); e != nil {
				return OntologyPublication{}, e
			}
		}
	}
	c := b.Candidate
	name := c.ExtractionID
	if len(c.Elements) > 0 {
		name = c.Elements[0].Label
		if name == "" {
			name = c.Elements[0].Name
		}
	}
	v := OntologyPublication{Name: name, WorkspaceID: row.WorkspaceID.String(), ExtractionID: row.ExtractionID.String(), Version: row.Version, ReviewID: row.ReviewID.String(), CandidateDigest: c.Digest, ContentDigest: review.ContentDigest, CandidateRevision: c.Revision, BaseVersion: b.BaseVersion, InputDigest: c.InputDigest, BuildID: c.BuildID, EngineVersion: c.EngineVersion, Metamodel: c.Metamodel, ConsumerContract: b.ConsumerContract, ConsumerContractDigest: b.ConsumerContractDigest, ConnectorVersions: []string{}, Sources: c.Sources, Artifacts: []OntologyCandidateFile{}, Elements: c.Elements, Changes: b.Changes, PublishedBy: row.PublishedBy.String(), PublishedAt: row.CreatedAt.Time.Format(time.RFC3339Nano), ReviewState: state, Valid: state == "approved"}
	for _, f := range c.Artifacts {
		v.Artifacts = append(v.Artifacts, OntologyCandidateFile{Name: f.Name, Content: f.Content})
	}
	return v, nil
}
func (s *OntologyPublicationService) Publications(ctx context.Context, ws, id, actor pgtype.UUID, before, version int32) ([]OntologyPublication, error) {
	tx, q, err := s.begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows := []db.OntologyPublication{}
	if version > 0 {
		row, e := q.GetOntologyPublication(ctx, db.GetOntologyPublicationParams{WorkspaceID: ws, ExtractionID: id, Version: version})
		if e != nil {
			return nil, e
		}
		rows = append(rows, row)
	} else {
		rows, err = q.ListOntologyPublications(ctx, db.ListOntologyPublicationsParams{WorkspaceID: ws, ExtractionID: id, Version: before, Limit: 26})
		if err != nil {
			return nil, err
		}
	}
	result := []OntologyPublication{}
	for _, row := range rows {
		v, e := s.publicationView(ctx, q, row, actor)
		if e != nil {
			return nil, e
		}
		if version == 0 {
			v = publicationSummary(v)
		}
		result = append(result, v)
	}
	return result, tx.Commit(ctx)
}

// Library lists definitions independently from extraction and material visibility.
func (s *OntologyPublicationService) Library(ctx context.Context, ws, actor, before pgtype.UUID) ([]OntologyPublication, error) {
	tx, q, err := s.begin(ctx, ws, actor)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := q.ListOntologyPublicationLibrary(ctx, db.ListOntologyPublicationLibraryParams{WorkspaceID: ws, BeforeID: before, Limit: 26})
	if err != nil {
		return nil, err
	}
	result := []OntologyPublication{}
	for _, row := range rows {
		v, e := s.publicationView(ctx, q, row, actor)
		if e != nil {
			return nil, e
		}
		result = append(result, publicationSummary(v))
	}
	return result, tx.Commit(ctx)
}

// RequirePublished is the consuming service boundary. Reuse the fixed version's
// G0, but recheck current authority and evidence in the caller's transaction.
// Consumers must separately authorize their business data, tools and credentials.
func (s *OntologyPublicationService) RequirePublished(ctx context.Context, q *db.Queries, ws, id, actor pgtype.UUID, version int32, digest string) (OntologyPublication, error) {
	if _, err := q.LockStageReviewWorkspace(ctx, ws); err != nil {
		return OntologyPublication{}, err
	}
	if _, err := q.LockStageReviewMember(ctx, db.LockStageReviewMemberParams{WorkspaceID: ws, UserID: actor}); err != nil {
		return OntologyPublication{}, err
	}
	row, err := q.GetOntologyPublication(ctx, db.GetOntologyPublicationParams{WorkspaceID: ws, ExtractionID: id, Version: version})
	if err != nil {
		return OntologyPublication{}, err
	}
	view, err := s.publicationView(ctx, q, row, actor)
	if err != nil {
		return view, err
	}
	if err = s.reviews().RequireApproval(ctx, q, ws, row.ReviewID, actor, StageReviewBinding{Checkpoint: "G0", SubjectType: "ontology", SubjectID: id, Action: "publish", ContentDigest: digest, OntologyVersion: row.CandidateDigest, ConnectorVersions: []string{}, TargetState: "published", Scope: map[string]string{"workspace_id": ws.String(), "extraction_id": id.String(), "sharing": "definitions_only"}}); err != nil {
		return view, err
	}
	if !view.Valid || view.ContentDigest != digest {
		return view, ErrOntologyExtractionConflict
	}
	return view, nil
}

func publicationSummary(v OntologyPublication) OntologyPublication {
	v.Artifacts = []OntologyCandidateFile{}
	v.Elements = []OntologyCandidateElement{}
	v.Changes = []OntologyDefinitionChange{}
	return v
}
