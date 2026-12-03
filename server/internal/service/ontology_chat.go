package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrOntologyChatRuntime = errors.New("ontology chat requires the built-in runtime")
var ErrOntologyChatSources = errors.New("ontology chat requires valid source attachments in the first message")

// OntologyChatStart contains source bytes read before opening the chat transaction.
type OntologyChatStart struct {
	Extractions *OntologyExtractionService
	Materials   []OntologySourceMaterialInput
}

func (start OntologyChatStart) attach(ctx context.Context, q *db.Queries, session db.ChatSession, requested, bound []pgtype.UUID) error {
	if session.OntologyExtractionID.Valid {
		if len(start.Materials) != 0 {
			return ErrOntologyChatSources
		}
		return nil
	}
	if len(start.Materials) == 0 || len(requested) != len(start.Materials) || len(bound) != len(requested) {
		return ErrOntologyChatSources
	}

	extractions := *start.Extractions
	extractions.Queries = q
	materials := OntologySourceMaterialService{Queries: q}
	input := OntologyExtractionInput{ClientToken: session.ID.String()}
	for _, source := range start.Materials {
		_, revision, err := materials.createInTx(ctx, q, session.WorkspaceID, session.CreatorID, source)
		if err != nil {
			return err
		}
		input.Sources = append(input.Sources, OntologySourceReference{MaterialID: revision.MaterialID, Revision: revision.Revision})
	}
	extraction, err := extractions.Create(ctx, session.WorkspaceID, session.CreatorID, pgtype.UUID{}, false, input)
	if err != nil {
		return err
	}
	var extractionID pgtype.UUID
	if err := extractionID.Scan(extraction.ID); err != nil {
		return err
	}
	return q.LinkOntologyChatExtraction(ctx, db.LinkOntologyChatExtractionParams{
		ID: session.ID, WorkspaceID: session.WorkspaceID, OntologyExtractionID: extractionID,
	})
}
