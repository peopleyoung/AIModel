package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ValidateAssetImportFile uses the same declaration contract as catalog writes.
func ValidateAssetImportFile(file AssetFileInput) error {
	in := AssetVersionInput{Label: "import-preview", SourceSummary: "import-preview", Files: []AssetFileInput{file}}
	return normalizeAssetVersion(&in)
}

// ImportAttachment copies an authorized source through the durable upload
// protocol. The caller supplies an opener, never a URL to fetch. Every retry
// rereads and hashes the complete source; only persisted parts may be skipped.
// The final managed receipt and source audit are committed together by Complete.
func (s *AssetTransferService) ImportAttachment(ctx context.Context, ws, id, actor, source pgtype.UUID, spec assetstore.ObjectSpec, open func(context.Context) (io.ReadCloser, error)) (AssetUploadState, error) {
	var u db.AssetUploadSession
	err := s.transaction(ctx, ws, actor, func(q *db.Queries, _ db.Member) (err error) {
		u, err = s.ownerUpload(ctx, q, ws, id, actor)
		if err != nil {
			return err
		}
		if u.ExpectedSize != spec.Size || u.ExpectedSha256 != spec.SHA256 || !source.Valid {
			return ErrAssetConflict
		}
		if _, err = q.GetAttachment(ctx, db.GetAttachmentParams{WorkspaceID: ws, ID: source}); err != nil {
			return err
		}
		if u.SourceKind != "" && (u.SourceKind != "attachment" || u.SourceReferenceID != source) {
			return ErrAssetConflict
		}
		if u.State == "complete" || u.State == "sealing" {
			if u.SourceKind != "attachment" || u.SourceReferenceID != source {
				return ErrAssetConflict
			}
			return nil
		}
		if err = s.current(ctx, q, u); err != nil {
			return err
		}
		u, err = q.BindAssetUploadAttachmentSource(ctx, db.BindAssetUploadAttachmentSourceParams{WorkspaceID: ws, ID: id, SourceReferenceID: source})
		return transferConflict(err)
	})
	if err != nil {
		return AssetUploadState{}, err
	}
	if u.State == "complete" {
		return s.State(ctx, ws, id, actor)
	}
	if u.State == "sealing" {
		return s.Complete(ctx, ws, id, actor)
	}
	return s.copyDeclaredUpload(ctx, ws, id, actor, spec, open)
}

// copyDeclaredUpload is shared by trusted source adapters after they bind and
// authorize their source. Only persisted complete parts can be skipped.
func (s *AssetTransferService) copyDeclaredUpload(ctx context.Context, ws, id, actor pgtype.UUID, spec assetstore.ObjectSpec, open func(context.Context) (io.ReadCloser, error)) (AssetUploadState, error) {
	if _, err := s.Initialize(ctx, ws, id, actor); err != nil {
		return AssetUploadState{}, err
	}
	state, err := s.State(ctx, ws, id, actor)
	if err != nil {
		return state, err
	}
	if state.State != "uploading" {
		return state, ErrAssetConflict
	}
	reader, err := open(ctx)
	if err != nil {
		return state, err
	}
	defer reader.Close()
	hash := sha256.New()
	bounded := io.TeeReader(io.LimitReader(reader, spec.Size+1), hash)
	done := make(map[int32]bool, len(state.CompletedParts))
	for _, n := range state.CompletedParts {
		done[n] = true
	}
	var copied int64
	for number := int32(1); number <= state.PartCount; number++ {
		if err = ctx.Err(); err != nil {
			return state, err
		}
		size := min(state.PartSize, spec.Size-copied)
		part, err := io.ReadAll(io.LimitReader(bounded, size))
		if err != nil {
			return state, err
		}
		if int64(len(part)) != size {
			return state, assetstore.ErrIntegrity
		}
		copied += size
		if done[number] {
			continue
		}
		digest := sha256.Sum256(part)
		if err = s.PutPart(ctx, ws, id, actor, number, assetstore.ObjectSpec{Size: size, SHA256: hex.EncodeToString(digest[:])}, bytes.NewReader(part)); err != nil {
			return state, err
		}
	}
	n, readErr := io.CopyN(io.Discard, bounded, 1)
	if n != 0 || readErr != io.EOF || copied != spec.Size || hex.EncodeToString(hash.Sum(nil)) != spec.SHA256 {
		return state, assetstore.ErrIntegrity
	}
	return s.Complete(ctx, ws, id, actor)
}
