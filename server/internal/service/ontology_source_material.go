package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const OntologyMaterialMaxContentBytes = 1 << 20

var ErrOntologySourceMaterialInvalid = errors.New("invalid ontology source material")
var ErrOntologySourceMaterialConflict = errors.New("source material revision changed")

type OntologySourceMaterialInput struct {
	ContentSummary    string `json:"content_summary"`
	ProjectResourceID string `json:"project_resource_id"`
	ExpectedRevision  int32  `json:"expected_revision"`
	Name              string `json:"name"`
	MaterialType      string `json:"material_type"`
	OriginalSource    string `json:"original_source"`
	SourceVersion     string `json:"source_version"`
	CodeNature        string `json:"code_nature"`
	AccessScope       string `json:"access_scope"`
	Content           string `json:"content"`
}

type OntologySourceMaterial struct {
	ContentSummary string `json:"content_summary"`
	ID             string `json:"id"`
	WorkspaceID    string `json:"workspace_id"`
	LatestRevision int32  `json:"latest_revision"`
	Name           string `json:"name"`
	MaterialType   string `json:"material_type"`
	OriginalSource string `json:"original_source"`
	SourceVersion  string `json:"source_version"`
	CodeNature     string `json:"code_nature"`
	AccessScope    string `json:"access_scope"`
	SHA256         string `json:"sha256"`
	CreatedBy      string `json:"created_by"`
	CreatedAt      string `json:"created_at"`
}

type OntologySourceMaterialRevision struct {
	ContentSummary    string `json:"content_summary"`
	ProjectResourceID string `json:"project_resource_id"`
	MaterialID        string `json:"material_id"`
	Revision          int32  `json:"revision"`
	Name              string `json:"name"`
	MaterialType      string `json:"material_type"`
	OriginalSource    string `json:"original_source"`
	SourceVersion     string `json:"source_version"`
	CodeNature        string `json:"code_nature"`
	AccessScope       string `json:"access_scope"`
	Content           string `json:"content"`
	SHA256            string `json:"sha256"`
	CreatedBy         string `json:"created_by"`
	CreatedAt         string `json:"created_at"`
}

type OntologySourceMaterialPage struct {
	Items      []OntologySourceMaterial `json:"items"`
	NextCursor string                   `json:"next_cursor"`
}

type ontologyMaterialCursor struct {
	WorkspaceID        string    `json:"workspace_id"`
	IncludeMaintainers bool      `json:"include_maintainers"`
	ID                 string    `json:"id"`
	CreatedAt          time.Time `json:"created_at"`
}

type OntologySourceMaterialService struct {
	Queries   *db.Queries
	TxStarter TxStarter
}

func DecodeOntologySourceMaterialInput(r io.Reader, input *OntologySourceMaterialInput) error {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		return fmt.Errorf("%w: malformed request", ErrOntologySourceMaterialInvalid)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing request data", ErrOntologySourceMaterialInvalid)
	}
	return nil
}

func normalizeOntologySourceMaterialInput(input OntologySourceMaterialInput) (OntologySourceMaterialInput, string, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.ContentSummary = strings.TrimSpace(input.ContentSummary)
	input.MaterialType = strings.TrimSpace(input.MaterialType)
	input.OriginalSource = strings.TrimSpace(input.OriginalSource)
	input.SourceVersion = strings.TrimSpace(input.SourceVersion)
	input.CodeNature = strings.TrimSpace(input.CodeNature)
	input.AccessScope = strings.TrimSpace(input.AccessScope)
	if input.Name == "" || len(input.Name) > 200 || input.OriginalSource == "" || len(input.OriginalSource) > 500 || len(input.SourceVersion) > 200 ||
		strings.ContainsRune(input.Name, '\x00') || strings.ContainsRune(input.OriginalSource, '\x00') || strings.ContainsRune(input.SourceVersion, '\x00') ||
		len(input.ContentSummary) > 2000 || strings.ContainsRune(input.ContentSummary, '\x00') {
		return OntologySourceMaterialInput{}, "", ErrOntologySourceMaterialInvalid
	}
	switch input.MaterialType {
	case "procedure", "policy", "api_contract", "database_schema", "code", "sample", "other":
	default:
		return OntologySourceMaterialInput{}, "", ErrOntologySourceMaterialInvalid
	}
	if input.MaterialType == "code" {
		if input.CodeNature != "current" && input.CodeNature != "historical" {
			return OntologySourceMaterialInput{}, "", ErrOntologySourceMaterialInvalid
		}
	} else if input.CodeNature != "not_code" {
		return OntologySourceMaterialInput{}, "", ErrOntologySourceMaterialInvalid
	}
	if input.AccessScope != "workspace" && input.AccessScope != "maintainers" {
		return OntologySourceMaterialInput{}, "", ErrOntologySourceMaterialInvalid
	}
	if !utf8.ValidString(input.Content) || strings.ContainsRune(input.Content, '\x00') || len(input.Content) == 0 || len(input.Content) > OntologyMaterialMaxContentBytes || strings.TrimSpace(input.Content) == "" {
		return OntologySourceMaterialInput{}, "", ErrOntologySourceMaterialInvalid
	}
	digest := sha256.Sum256([]byte(input.Content))
	return input, hex.EncodeToString(digest[:]), nil
}

func (s *OntologySourceMaterialService) Create(ctx context.Context, workspaceID, actorID pgtype.UUID, input OntologySourceMaterialInput) (OntologySourceMaterial, OntologySourceMaterialRevision, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("begin ontology material transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	material, revision, err := s.createInTx(ctx, s.Queries.WithTx(tx), workspaceID, actorID, input)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("commit ontology material: %w", err)
	}
	return material, revision, nil
}

func (s *OntologySourceMaterialService) createInTx(ctx context.Context, queries *db.Queries, workspaceID, actorID pgtype.UUID, input OntologySourceMaterialInput) (OntologySourceMaterial, OntologySourceMaterialRevision, error) {
	if input.ExpectedRevision != 0 {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, ErrOntologySourceMaterialInvalid
	}
	normalized, digest, err := normalizeOntologySourceMaterialInput(input)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, err
	}
	material, err := queries.CreateOntologySourceMaterial(ctx, db.CreateOntologySourceMaterialParams{
		ID: dbid.NewV7(), WorkspaceID: workspaceID, CreatedBy: actorID,
	})
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("create ontology material: %w", err)
	}
	revision, err := s.createRevision(ctx, queries, workspaceID, material.ID, 1, actorID, normalized, digest)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("create initial ontology material revision: %w", err)
	}
	if rows, err := queries.SetOntologySourceMaterialLatestRevision(ctx, db.SetOntologySourceMaterialLatestRevisionParams{
		ID: material.ID, WorkspaceID: workspaceID, Revision: 1, PreviousRevision: 0,
	}); err != nil || rows != 1 {
		if err != nil {
			return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("set initial ontology material revision: %w", err)
		}
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, errors.New("initial ontology material revision changed")
	}
	material.LatestRevision = 1
	return ontologySourceMaterialDTO(material, revision), ontologySourceMaterialRevisionDTO(revision), nil
}

func (s *OntologySourceMaterialService) AddRevision(ctx context.Context, workspaceID, materialID, actorID pgtype.UUID, input OntologySourceMaterialInput) (OntologySourceMaterial, OntologySourceMaterialRevision, error) {
	if input.ExpectedRevision < 1 {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, ErrOntologySourceMaterialInvalid
	}
	normalized, digest, err := normalizeOntologySourceMaterialInput(input)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, err
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("begin ontology material revision transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	queries := s.Queries.WithTx(tx)
	material, err := queries.LockOntologySourceMaterial(ctx, db.LockOntologySourceMaterialParams{WorkspaceID: workspaceID, ID: materialID})
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, err
	}
	if material.LatestRevision != input.ExpectedRevision {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, ErrOntologySourceMaterialConflict
	}
	nextRevision := material.LatestRevision + 1
	revision, err := s.createRevision(ctx, queries, workspaceID, material.ID, nextRevision, actorID, normalized, digest)
	if err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("create ontology material revision: %w", err)
	}
	if rows, err := queries.SetOntologySourceMaterialLatestRevision(ctx, db.SetOntologySourceMaterialLatestRevisionParams{
		ID: material.ID, WorkspaceID: workspaceID, Revision: nextRevision, PreviousRevision: material.LatestRevision,
	}); err != nil || rows != 1 {
		if err != nil {
			return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("advance ontology material revision: %w", err)
		}
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, errors.New("ontology material revision changed")
	}
	if err := tx.Commit(ctx); err != nil {
		return OntologySourceMaterial{}, OntologySourceMaterialRevision{}, fmt.Errorf("commit ontology material revision: %w", err)
	}
	material.LatestRevision = nextRevision
	return ontologySourceMaterialDTO(material, revision), ontologySourceMaterialRevisionDTO(revision), nil
}

func (s *OntologySourceMaterialService) Get(ctx context.Context, workspaceID, materialID pgtype.UUID) (OntologySourceMaterial, error) {
	row, err := s.Queries.GetOntologySourceMaterial(ctx, db.GetOntologySourceMaterialParams{WorkspaceID: workspaceID, ID: materialID})
	if err != nil {
		return OntologySourceMaterial{}, err
	}
	return ontologySourceMaterialRowDTO(row), nil
}

func (s *OntologySourceMaterialService) GetRevision(ctx context.Context, workspaceID, materialID pgtype.UUID, revisionNumber int32) (OntologySourceMaterialRevision, error) {
	row, err := s.Queries.GetOntologySourceMaterialRevision(ctx, db.GetOntologySourceMaterialRevisionParams{
		WorkspaceID: workspaceID, MaterialID: materialID, Revision: revisionNumber,
	})
	if err != nil {
		return OntologySourceMaterialRevision{}, err
	}
	if row.ProjectResourceID.Valid {
		if _, err := s.Queries.GetProjectResourceInWorkspace(ctx, db.GetProjectResourceInWorkspaceParams{ID: row.ProjectResourceID, WorkspaceID: workspaceID}); err != nil {
			return OntologySourceMaterialRevision{}, err
		}
	}
	return ontologySourceMaterialRevisionDTO(row), nil
}

func (s *OntologySourceMaterialService) List(ctx context.Context, workspaceID pgtype.UUID, includeMaintainers bool, cursor string, limit int32) (OntologySourceMaterialPage, error) {
	if limit < 1 || limit > 100 {
		return OntologySourceMaterialPage{}, ErrOntologySourceMaterialInvalid
	}
	var beforeCreatedAt pgtype.Timestamptz
	var beforeID pgtype.UUID
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(raw) > 1024 {
			return OntologySourceMaterialPage{}, ErrOntologySourceMaterialInvalid
		}
		var decoded ontologyMaterialCursor
		if json.Unmarshal(raw, &decoded) != nil || decoded.WorkspaceID != util.UUIDToString(workspaceID) || decoded.IncludeMaintainers != includeMaintainers || decoded.ID == "" || decoded.CreatedAt.IsZero() {
			return OntologySourceMaterialPage{}, ErrOntologySourceMaterialInvalid
		}
		beforeID, err = util.ParseUUID(decoded.ID)
		if err != nil {
			return OntologySourceMaterialPage{}, ErrOntologySourceMaterialInvalid
		}
		beforeCreatedAt = pgtype.Timestamptz{Time: decoded.CreatedAt.UTC(), Valid: true}
	}
	rows, err := s.Queries.ListOntologySourceMaterials(ctx, db.ListOntologySourceMaterialsParams{
		WorkspaceID: workspaceID, IncludeMaintainers: includeMaintainers,
		BeforeCreatedAt: beforeCreatedAt, BeforeID: beforeID, PageLimit: limit + 1,
	})
	if err != nil {
		return OntologySourceMaterialPage{}, err
	}
	page := OntologySourceMaterialPage{Items: make([]OntologySourceMaterial, 0, len(rows))}
	hasMore := int32(len(rows)) > limit
	if hasMore {
		rows = rows[:limit]
	}
	for _, row := range rows {
		page.Items = append(page.Items, ontologySourceMaterialListRowDTO(row))
	}
	if hasMore {
		last := rows[len(rows)-1]
		encoded, err := json.Marshal(ontologyMaterialCursor{
			WorkspaceID: util.UUIDToString(workspaceID), IncludeMaintainers: includeMaintainers,
			ID: util.UUIDToString(last.ID), CreatedAt: last.CreatedAt.Time.UTC(),
		})
		if err != nil {
			return OntologySourceMaterialPage{}, err
		}
		page.NextCursor = base64.RawURLEncoding.EncodeToString(encoded)
	}
	return page, nil
}

func (s *OntologySourceMaterialService) createRevision(ctx context.Context, queries *db.Queries, workspaceID, materialID pgtype.UUID, number int32, actorID pgtype.UUID, input OntologySourceMaterialInput, digest string) (db.OntologySourceMaterialRevision, error) {
	var resourceID pgtype.UUID
	if input.ProjectResourceID != "" {
		var err error
		resourceID, err = util.ParseUUID(input.ProjectResourceID)
		if err != nil {
			return db.OntologySourceMaterialRevision{}, ErrOntologySourceMaterialInvalid
		}
		if _, err := queries.GetProjectResourceInWorkspace(ctx, db.GetProjectResourceInWorkspaceParams{ID: resourceID, WorkspaceID: workspaceID}); err != nil {
			return db.OntologySourceMaterialRevision{}, err
		}
	}
	return queries.CreateOntologySourceMaterialRevision(ctx, db.CreateOntologySourceMaterialRevisionParams{
		ContentSummary:    input.ContentSummary,
		ProjectResourceID: resourceID,
		ID:                dbid.NewV7(), WorkspaceID: workspaceID, MaterialID: materialID, Revision: number,
		Name: input.Name, MaterialType: input.MaterialType, OriginalSource: input.OriginalSource,
		SourceVersion: input.SourceVersion, CodeNature: input.CodeNature, AccessScope: input.AccessScope,
		Content: input.Content, Sha256: digest, CreatedBy: actorID,
	})
}

func ontologySourceMaterialDTO(material db.OntologySourceMaterial, revision db.OntologySourceMaterialRevision) OntologySourceMaterial {
	return OntologySourceMaterial{
		ContentSummary: revision.ContentSummary,
		ID:             util.UUIDToString(material.ID), WorkspaceID: util.UUIDToString(material.WorkspaceID),
		LatestRevision: material.LatestRevision, Name: revision.Name, MaterialType: revision.MaterialType,
		OriginalSource: revision.OriginalSource, SourceVersion: revision.SourceVersion,
		CodeNature: revision.CodeNature, AccessScope: revision.AccessScope, SHA256: revision.Sha256,
		CreatedBy: util.UUIDToString(material.CreatedBy), CreatedAt: material.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
	}
}

func ontologySourceMaterialRowDTO(row db.GetOntologySourceMaterialRow) OntologySourceMaterial {
	return OntologySourceMaterial{
		ContentSummary: row.ContentSummary,
		ID:             util.UUIDToString(row.ID), WorkspaceID: util.UUIDToString(row.WorkspaceID),
		LatestRevision: row.LatestRevision, Name: row.Name, MaterialType: row.MaterialType,
		OriginalSource: row.OriginalSource, SourceVersion: row.SourceVersion,
		CodeNature: row.CodeNature, AccessScope: row.AccessScope, SHA256: row.Sha256,
		CreatedBy: util.UUIDToString(row.CreatedBy), CreatedAt: row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
	}
}

func ontologySourceMaterialListRowDTO(row db.ListOntologySourceMaterialsRow) OntologySourceMaterial {
	return OntologySourceMaterial{
		ContentSummary: row.ContentSummary,
		ID:             util.UUIDToString(row.ID), WorkspaceID: util.UUIDToString(row.WorkspaceID),
		LatestRevision: row.LatestRevision, Name: row.Name, MaterialType: row.MaterialType,
		OriginalSource: row.OriginalSource, SourceVersion: row.SourceVersion,
		CodeNature: row.CodeNature, AccessScope: row.AccessScope, SHA256: row.Sha256,
		CreatedBy: util.UUIDToString(row.CreatedBy), CreatedAt: row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
	}
}

func ontologySourceMaterialRevisionDTO(row db.OntologySourceMaterialRevision) OntologySourceMaterialRevision {
	return OntologySourceMaterialRevision{
		ContentSummary:    row.ContentSummary,
		ProjectResourceID: util.UUIDToString(row.ProjectResourceID),
		MaterialID:        util.UUIDToString(row.MaterialID), Revision: row.Revision,
		Name: row.Name, MaterialType: row.MaterialType, OriginalSource: row.OriginalSource,
		SourceVersion: row.SourceVersion, CodeNature: row.CodeNature, AccessScope: row.AccessScope,
		Content: row.Content, SHA256: row.Sha256, CreatedBy: util.UUIDToString(row.CreatedBy),
		CreatedAt: row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
	}
}
