package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/assetimport"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/service"
)

func TestAssetDirectoryImportPreviewResumeAndSourcesRemain(t *testing.T) {
	s := newAssetTestScope(t)
	record := s.create(t, "Directory import", service.AssetVersionInput{Label: "directory-v1", SourceSummary: "synthetic node inputs"})
	store, err := assetstore.NewLocal(filepath.Join(t.TempDir(), "private-assets"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := *testHandler
	h.AssetTransfers = &service.AssetTransferService{Queries: h.Queries, TxStarter: h.TxStarter, Bytes: store, Policy: service.DefaultAssetStoragePolicy()}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("X-User-ID", s.member)
			next.ServeHTTP(w, r)
		})
	})
	var fail atomic.Bool
	fail.Store(true)
	var first, second atomic.Int32
	router.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Get("/asset-storage", h.AssetStorageCapabilities)
		r.Get("/assets/{assetId}/versions/{versionId}", h.GetAsset)
		r.Get("/assets/{assetId}/versions/{versionId}/files", h.ListAssetFiles)
		r.Put("/assets/{assetId}/versions/{versionId}", h.SaveAssetVersion)
		r.Post("/assets/{assetId}/versions/{versionId}/uploads", h.ReserveAssetUpload)
		r.Get("/asset-uploads/{uploadId}", h.GetAssetUpload)
		r.Post("/asset-uploads/{uploadId}/start", h.InitializeAssetUpload)
		r.Post("/asset-uploads/{uploadId}/complete", h.CompleteAssetUpload)
		r.Put("/asset-uploads/{uploadId}/parts/{partNumber}", func(w http.ResponseWriter, r *http.Request) {
			if chi.URLParam(r, "partNumber") == "1" {
				first.Add(1)
			} else {
				second.Add(1)
				if fail.Swap(false) {
					writeError(w, 503, "synthetic interrupted upload")
					return
				}
			}
			h.PutAssetUploadPart(w, r)
		})
	})
	server := httptest.NewServer(router)
	defer server.Close()
	client := cli.NewAPIClient(server.URL, s.ws, "synthetic-human-token")
	target := assetimport.Target{ServerURL: server.URL, WorkspaceID: s.ws, AssetID: record.Asset.ID.String(), VersionID: record.Version.ID.String()}
	root := t.TempDir()
	payload := strings.Repeat("s", 9<<20)
	if err = os.WriteFile(filepath.Join(root, "data.json"), []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "empty.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	policy := assetimport.Policy{Version: 1, WorkspaceID: s.ws, NodeID: "synthetic-training-node", Roots: map[string]string{"datasets": root}}
	ctx := context.Background()
	plan, err := assetimport.Preview(ctx, client, target, policy, "datasets", ".", "data")
	if err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_upload_session WHERE workspace_id=$1", s.ws); n != 0 {
		t.Fatal("preview wrote an upload")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_file WHERE workspace_id=$1", s.ws); n != 0 {
		t.Fatal("preview changed declaration")
	}
	if _, err = assetimport.Commit(ctx, client, target, policy, plan, nil); err == nil {
		t.Fatal("interrupted part unexpectedly succeeded")
	}
	// A fresh client and the same saved plan reuse the durable upload identity.
	client = cli.NewAPIClient(server.URL, s.ws, "synthetic-human-token")
	for range 2 {
		result, err := assetimport.Commit(ctx, client, target, policy, plan, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Files != 2 || result.Bytes != int64(len(payload)) || result.Publication != "draft" || result.HumanReview != "unknown" {
			t.Fatalf("result %+v", result)
		}
	}
	if first.Load() != 2 || second.Load() != 2 {
		t.Fatalf("resume reuploaded persisted parts: first=%d second=%d", first.Load(), second.Load())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_object_receipt WHERE workspace_id=$1", s.ws); n != 2 {
		t.Fatalf("duplicate/lost receipts %d", n)
	}
	var digest, review, publication string
	dbfx.QueryRow(t, "SELECT manifest_digest,review_status,publication_status FROM asset_version WHERE id=$1", record.Version.ID).Scan(&digest, &review, &publication)
	if len(digest) != 64 || review != "unknown" || publication != "draft" {
		t.Fatalf("governance %s %s %s", digest, review, publication)
	}
	data, err := os.ReadFile(filepath.Join(root, "data.json"))
	if err != nil || string(data) != payload {
		t.Fatal("source was modified")
	}
	before := sha256.Sum256(data)
	if hex.EncodeToString(before[:]) != plan.Files[0].SHA256 {
		t.Fatal("preview digest mismatch")
	}
	if err = os.WriteFile(filepath.Join(root, "data.json"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = assetimport.Commit(ctx, client, target, policy, plan, nil); !errors.Is(err, assetimport.ErrSourceChanged) {
		t.Fatalf("accepted changed source: %v", err)
	}
	if err = os.WriteFile(filepath.Join(root, "data.json"), []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", s.ws, s.member)
	if _, err = assetimport.Commit(ctx, client, target, policy, plan, nil); err == nil {
		t.Fatal("accepted revoked member")
	}
}
