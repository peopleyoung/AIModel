package handler

import (
	"context"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func assetImportFixture(t *testing.T) (*assetTransferTest, *Handler, string, *mockStorage) {
	t.Helper()
	f := newAssetTransferTest(t, "synthetic attachment")
	store := &mockStorage{files: map[string][]byte{"fixture/object": []byte(f.payload)}}
	source := dbfx.Insert(t, "attachment", testutil.Cols{"workspace_id": f.scope.ws, "uploader_type": "member", "uploader_id": f.scope.member, "filename": "data.json", "url": "https://cdn.example.com/fixture/object", "content_type": "", "size_bytes": len(f.payload)})
	h := *testHandler
	h.AssetTransfers = f.svc
	h.Storage = store
	return f, &h, source, store
}
func assetImportPreview(t *testing.T, f *assetTransferTest, h *Handler, source string) string {
	t.Helper()
	row := f.row(t)
	var preview struct {
		Token  string                 `json:"preview_token"`
		File   service.AssetFileInput `json:"file"`
		Copied bool                   `json:"source_files_copied"`
	}
	testutil.Call(t, h.PreviewAssetAttachmentImport, f.scope.request("POST", "/preview", f.scope.member, map[string]any{"attachment_id": source}, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID))).Want(200).JSON(&preview)
	if preview.Copied || preview.File.SHA256 != f.upload.SHA256 || preview.File.SizeBytes == nil || *preview.File.SizeBytes != int64(len(f.payload)) || preview.Token == "" {
		t.Fatalf("invalid dry run: %+v", preview)
	}
	return preview.Token
}
func TestAssetAttachmentImportDryRunCommitAndRestart(t *testing.T) {
	f, h, source, _ := assetImportFixture(t)
	token := assetImportPreview(t, f, h, source)
	if f.receiptCount(t) != 0 || f.row(t).BackendUploadID != "" {
		t.Fatal("dry-run copied bytes or initialized storage")
	}
	body := map[string]string{"preview_token": token}
	var out service.AssetUploadState
	for i := 0; i < 2; i++ {
		// A fresh service instance represents an HTTP retry after process restart.
		svc := *f.svc
		h.AssetTransfers = &svc
		testutil.Call(t, h.ImportAssetAttachment, f.scope.request("POST", "/copy", f.scope.member, body, "uploadId", uuidToString(f.upload.ID))).Want(200).JSON(&out)
		if out.State != "complete" || out.SourceKind != "attachment" || uuidToString(out.SourceReferenceID) != source {
			t.Fatalf("import state %+v", out)
		}
	}
	if f.receiptCount(t) != 1 {
		t.Fatal("retry duplicated receipt")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_audit WHERE asset_id=$1 AND action='attachment_imported'", f.record.Asset.ID); n != 1 {
		t.Fatal("source audit was duplicated or omitted")
	}
	row := f.row(t)
	version, err := testHandler.Queries.GetAssetVersion(context.Background(), db.GetAssetVersionParams{WorkspaceID: row.WorkspaceID, AssetID: row.AssetID, ID: row.VersionID})
	if err != nil {
		t.Fatal(err)
	}
	if version.PublicationStatus != "draft" || version.ReviewStatus != "unknown" || version.VerificationStatus != "verified" {
		t.Fatal("import changed governance state")
	}
	testutil.Call(t, h.DownloadAssetFile, f.scope.request("GET", "/content", f.scope.owner, nil, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID), "fileId", uuidToString(row.FileID))).Want(200)
}
func TestAssetAttachmentImportRejectsChangedSourceAndTamperedPreview(t *testing.T) {
	f, h, source, store := assetImportFixture(t)
	token := assetImportPreview(t, f, h, source)
	req := func(token, user string) {
		testutil.Call(t, h.ImportAssetAttachment, f.scope.request("POST", "/copy", user, map[string]string{"preview_token": token}, "uploadId", uuidToString(f.upload.ID))).Want(403)
	}
	req(token+"tampered", f.scope.member)
	req(token, f.scope.owner)
	preview, ok := decodeAssetAttachmentPreview(token, time.Now())
	if !ok {
		t.Fatal("preview decode failed")
	}
	preview.Expires = time.Now().Add(-time.Second).Unix()
	req(encodeAssetAttachmentPreview(preview), f.scope.member)
	store.mu.Lock()
	store.files["fixture/object"] = []byte(strings.Repeat("x", len(f.payload)))
	store.mu.Unlock()
	testutil.Call(t, h.ImportAssetAttachment, f.scope.request("POST", "/copy", f.scope.member, map[string]string{"preview_token": token}, "uploadId", uuidToString(f.upload.ID))).Want(422)
	if f.receiptCount(t) != 0 {
		t.Fatal("changed source produced a receipt")
	}
	row := f.row(t)
	if row.State == "complete" {
		t.Fatal("changed source was sealed")
	}
}
func TestAssetAttachmentImportRejectsCrossWorkspaceRevocationAndMachine(t *testing.T) {
	f, h, source, _ := assetImportFixture(t)
	row := f.row(t)
	for _, sourceHeader := range []string{"task_token", "cloud_pat"} {
		req := f.scope.request("POST", "/preview", f.scope.member, map[string]string{"attachment_id": source}, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID))
		req.Header.Set("X-Actor-Source", sourceHeader)
		testutil.Call(t, h.PreviewAssetAttachmentImport, req).Want(403)
	}
	other := newAssetTestScope(t)
	foreign := dbfx.Insert(t, "attachment", testutil.Cols{"workspace_id": other.ws, "uploader_type": "member", "uploader_id": other.member, "filename": "foreign.json", "url": "https://cdn.example.com/fixture/object", "content_type": "", "size_bytes": len(f.payload)})
	testutil.Call(t, h.PreviewAssetAttachmentImport, f.scope.request("POST", "/preview", f.scope.member, map[string]string{"attachment_id": foreign}, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID))).Want(404)
	token := assetImportPreview(t, f, h, source)
	dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", f.scope.ws, f.scope.member)
	testutil.Call(t, h.ImportAssetAttachment, f.scope.request("POST", "/copy", f.scope.member, map[string]string{"preview_token": token}, "uploadId", uuidToString(f.upload.ID))).Want(404)
}

func TestAssetAttachmentImportReservesSourceAtomically(t *testing.T) {
	f, h, source, _ := assetImportFixture(t)
	preview := assetImportPreview(t, f, h, source)
	row := f.row(t)
	if err := f.svc.Cancel(context.Background(), row.WorkspaceID, row.ID, row.ActorID); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"client_token": uuid.NewString(), "file_id": uuidToString(row.FileID), "revision": row.Revision, "attachment_preview_token": preview}
	var out service.AssetUploadState
	for i := 0; i < 2; i++ {
		testutil.Call(t, h.ReserveAssetUpload, f.scope.request("POST", "/reserve", f.scope.member, body, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID))).Want(201).JSON(&out)
		if out.SourceKind != "attachment" || uuidToString(out.SourceReferenceID) != source {
			t.Fatal("source identity lost between reserve and copy")
		}
	}
	listed, err := f.svc.List(context.Background(), row.WorkspaceID, row.AssetID, row.VersionID, row.ActorID, "", 100)
	if err != nil || len(listed.Items) != 1 || listed.Items[0].SourceKind != "attachment" {
		t.Fatalf("restart cannot discover source: %+v %v", listed, err)
	}
	body["attachment_preview_token"] = preview + "tampered"
	testutil.Call(t, h.ReserveAssetUpload, f.scope.request("POST", "/reserve", f.scope.member, body, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID))).Want(403)
}
