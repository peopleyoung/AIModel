package service

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/pkg/annotation"
)

type annotationMaskBytes struct {
	key     string
	payload []byte
}

func (s *annotationMaskBytes) ID() string { return "mask-test-store" }
func (s *annotationMaskBytes) ResumeOrStart(_ context.Context, key string) (assetstore.Upload, error) {
	s.key = key
	return assetstore.Upload{StoreID: s.ID(), Key: key, ID: "upload"}, nil
}
func (s *annotationMaskBytes) PutPart(_ context.Context, _ assetstore.Upload, number int32, spec assetstore.ObjectSpec, body io.Reader) (assetstore.Part, error) {
	s.payload, _ = io.ReadAll(body)
	return assetstore.Part{Number: number, Size: spec.Size, SHA256: spec.SHA256, ETag: "part"}, nil
}
func (s *annotationMaskBytes) Seal(_ context.Context, upload assetstore.Upload, _ []assetstore.Part, spec assetstore.ObjectSpec) (assetstore.Receipt, error) {
	return assetstore.Receipt{StoreID: s.ID(), Key: upload.Key, ObjectSpec: spec}, nil
}
func (s *annotationMaskBytes) Open(context.Context, string, *assetstore.ByteRange) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.payload)), nil
}
func (*annotationMaskBytes) AbortStaging(context.Context, string) error { return nil }
func (*annotationMaskBytes) Delete(context.Context, string) error       { return nil }

func TestOverflowMaskStoreUsesDownloadAnnotationMaskPrefixWithoutCleanupIntent(t *testing.T) {
	const width, height = 768, 768
	runs := make([]int, 0, width*height/2)
	remaining := width * height
	seed := uint32(7)
	for remaining > 0 {
		seed = seed*1664525 + 1013904223
		run := int(seed%3) + 1
		if run > remaining {
			run = remaining
		}
		runs = append(runs, run)
		remaining -= run
	}
	mask := annotation.MaskData{Encoding: "rle_counts", Size: [2]int{height, width}, Runs: runs}
	counts := annotation.EncodeCocoRLE(runs)
	if len(counts) <= annotation.InlineRLEMaxBytes {
		t.Fatalf("fixture does not overflow inline RLE: %d", len(counts))
	}
	pngData, err := maskPNGFromRLE(mask)
	if err != nil {
		t.Fatal(err)
	}
	workspace := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	task := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	item := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	store := &annotationMaskBytes{}
	transfers := &AssetTransferService{Bytes: store}
	receipt, err := StoreAnnotationMaskPNG(context.Background(), transfers, workspace, task, item, pngData)
	if err != nil {
		t.Fatal(err)
	}
	prefix := AnnotationMaskObjectKeyPrefix(workspace, task, item)
	if len(pngData) <= annotation.InlineRLEMaxBytes || !bytes.HasPrefix([]byte(receipt.Key), []byte(prefix)) {
		t.Fatalf("overflow mask key/payload invalid: key=%q bytes=%d", receipt.Key, len(pngData))
	}
	if store.key != receipt.Key || !bytes.Equal(store.payload, pngData) {
		t.Fatal("mask payload was not stored directly")
	}
	if transfers.Queries != nil || transfers.TxStarter != nil {
		t.Fatal("mask storage unexpectedly depends on cleanup-intent database writes")
	}
}
