package handler

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAssetHTTPRange(t *testing.T) {
	for _, tc := range []struct {
		raw                  string
		size, offset, length int64
		valid                bool
	}{
		{"bytes=0-2", 10, 0, 3, true}, {"bytes=2-", 10, 2, 8, true}, {"bytes=-3", 10, 7, 3, true}, {"bytes=-99", 10, 0, 10, true}, {"bytes=2-99", 10, 2, 8, true},
		{"bytes=10-", 10, 0, 0, false}, {"bytes=3-2", 10, 0, 0, false}, {"bytes=-0", 10, 0, 0, false}, {"bytes=+1-3", 10, 0, 0, false},
		{"bytes=1 -3", 10, 0, 0, false}, {"bytes=0-1,3-4", 10, 0, 0, false}, {"bytes=0-", 0, 0, 0, false}, {"items=0-1", 10, 0, 0, false},
		{"bytes=9223372036854775808-", 10, 0, 0, false}, {"bytes=0-9223372036854775808", 10, 0, 0, false},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			span, err := assetHTTPRange(tc.raw, tc.size)
			if tc.valid {
				if err != nil || span == nil || span.Offset != tc.offset || span.Length != tc.length {
					t.Fatalf("span=%+v err=%v", span, err)
				}
			} else if err == nil {
				t.Fatal("invalid range accepted")
			}
		})
	}
	if span, err := assetHTTPRange("", 0); span != nil || err != nil {
		t.Fatal("absent range should work for empty files")
	}
}

func TestAssetTransferHTTPRoundTripAndRange(t *testing.T) {
	f := newAssetTransferTest(t, "synthetic payload")
	h := *testHandler
	h.AssetTransfers = f.svc
	s := f.scope
	row := f.row(t)
	id := uuidToString(f.upload.ID)
	var out service.AssetUploadState
	testutil.Call(t, h.ReserveAssetUpload, s.request("POST", "/uploads", s.member, service.AssetUploadInput{ClientToken: uuidToString(row.ClientToken), FileID: uuidToString(row.FileID), Revision: 1}, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID))).Want(201).JSON(&out)
	if out.ID != f.upload.ID {
		t.Fatal("idempotency token created a duplicate intent")
	}
	testutil.Call(t, h.InitializeAssetUpload, s.request("POST", "/start", s.member, nil, "uploadId", id)).Want(200)
	part := s.request("PUT", "/part", s.member, f.payload, "uploadId", id, "partNumber", "1")
	part.Header.Set("Content-Type", "application/octet-stream")
	part.Header.Set("X-Asset-Part-SHA256", assetTestSpec(f.payload).SHA256)
	testutil.Call(t, h.PutAssetUploadPart, part).Want(204)
	testutil.Call(t, h.GetAssetUpload, s.request("GET", "/upload", s.member, nil, "uploadId", id)).Want(200).JSON(&out)
	if len(out.CompletedParts) != 1 {
		t.Fatal("part missing from resumed state")
	}
	testutil.Call(t, h.CompleteAssetUpload, s.request("POST", "/complete", s.member, nil, "uploadId", id)).Want(200)
	request := func(method string) *http.Request {
		return s.request(method, "/content", s.owner, nil, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID), "fileId", uuidToString(row.FileID))
	}
	full := testutil.Call(t, h.DownloadAssetFile, request("GET")).Want(200)
	if full.Body.String() != f.payload || full.Header().Get("Cache-Control") != "private, no-store" || full.Header().Get("Content-Type") != "application/octet-stream" || !strings.Contains(full.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("unsafe/incomplete download: %v %q", full.Header(), full.Body.String())
	}
	partialReq := request("GET")
	partialReq.Header.Set("Range", "bytes=2-5")
	partial := testutil.Call(t, h.DownloadAssetFile, partialReq).Want(206)
	if partial.Body.String() != f.payload[2:6] || partial.Header().Get("Content-Range") != "bytes 2-5/17" {
		t.Fatalf("bad range: %v %q", partial.Header(), partial.Body.String())
	}
	invalid := request("GET")
	invalid.Header.Set("Range", "bytes=1000-")
	testutil.Call(t, h.DownloadAssetFile, invalid).Want(416)
	stale := request("GET")
	stale.Header.Set("Range", "bytes=2-5")
	stale.Header.Set("If-Range", `"old-etag"`)
	if response := testutil.Call(t, h.DownloadAssetFile, stale).Want(200); response.Body.String() != f.payload {
		t.Fatal("If-Range mismatch used partial body")
	}
	head := testutil.Call(t, h.DownloadAssetFile, request("HEAD")).Want(200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != "17" {
		t.Fatal("invalid HEAD response")
	}
	dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", s.ws, s.owner)
	testutil.Call(t, h.DownloadAssetFile, request("GET")).Want(404)
}

func TestAssetTransferHTTPIsHumanOnly(t *testing.T) {
	f := newAssetTransferTest(t, "metadata only")
	h := *testHandler
	h.AssetTransfers = f.svc
	row := f.row(t)
	cases := []struct {
		name, method string
		handler      http.HandlerFunc
	}{
		{"reserve", "POST", h.ReserveAssetUpload}, {"initialize", "POST", h.InitializeAssetUpload}, {"part", "PUT", h.PutAssetUploadPart},
		{"complete", "POST", h.CompleteAssetUpload}, {"cancel", "DELETE", h.CancelAssetUpload}, {"state", "GET", h.GetAssetUpload}, {"content", "GET", h.DownloadAssetFile}, {"mint", "POST", h.MintAssetDownload}, {"list", "GET", h.ListAssetUploads},
	}
	for _, source := range []string{"task_token", "cloud_pat"} {
		for _, tc := range cases {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				req := f.scope.request(tc.method, "/assets", f.scope.owner, nil, "assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID), "fileId", uuidToString(row.FileID), "uploadId", uuidToString(row.ID), "partNumber", "1")
				req.Header.Set("X-Actor-Source", source)
				testutil.Call(t, tc.handler, req).Want(403)
			})
		}
	}
	var disabled map[string]any
	testutil.Call(t, testHandler.AssetStorageCapabilities, f.scope.request("GET", "/asset-storage", f.scope.member, nil)).Want(200).JSON(&disabled)
	if disabled["enabled"] != false {
		t.Fatal("unconfigured store advertised uploads")
	}
	testutil.Call(t, testHandler.InitializeAssetUpload, f.scope.request("POST", "/start", f.scope.member, nil, "uploadId", uuidToString(row.ID))).Want(503)
}

func TestAssetTransferStagingCleanupDoesNotDeleteManagedObject(t *testing.T) {
	f := newAssetTransferTest(t, "keep sealed bytes")
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("staging cleanup %d %v", n, err)
	}
	row := f.row(t)
	body, err := f.store.Open(context.Background(), row.ObjectKey, nil)
	if err != nil {
		t.Fatal("managed object removed:", err)
	}
	body.Close()
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE id=$1 AND mode='staging' AND state='complete'", row.ID); n != 1 {
		t.Fatal("staging cleanup receipt missing")
	}
	if f.receiptCount(t) != 1 {
		t.Fatal("staging cleanup altered object receipt")
	}
}

func TestAssetTransferWorkspaceDeletePreservesCleanupIntent(t *testing.T) {
	f := newAssetTransferTest(t, "deleted workspace")
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	row := f.row(t)
	if err := testHandler.Queries.DeleteWorkspace(context.Background(), row.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM asset_cleanup_intent WHERE id=$1 AND mode='object' AND state='pending' AND not_before>now()+interval '29 days'", row.ID); n != 1 {
		t.Fatal("workspace teardown lost retention cleanup intent")
	}
	for _, table := range []string{"asset_upload_session", "asset_upload_part", "asset_object_receipt"} {
		if n := dbfx.Count(t, "SELECT count(*) FROM "+table+" WHERE workspace_id=$1", row.WorkspaceID); n != 0 {
			t.Fatal("workspace ledger rows remain:", table)
		}
	}
	body, err := f.store.Open(context.Background(), row.ObjectKey, nil)
	if err != nil {
		t.Fatal("workspace removal immediately deleted bytes:", err)
	}
	body.Close()
}

func TestAssetDownloadSignatureScopeAndExpiry(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	exp := now.Add(time.Minute).Unix()
	sig := assetDownloadSignature("ws", "asset", "version", "file", "actor", exp)
	if !verifyAssetDownload("ws", "asset", "version", "file", "actor", strconv.FormatInt(exp, 10), sig, now) {
		t.Fatal("valid grant rejected")
	}
	for i := 0; i < 5; i++ {
		ids := []string{"ws", "asset", "version", "file", "actor"}
		ids[i] += "-other"
		if verifyAssetDownload(ids[0], ids[1], ids[2], ids[3], ids[4], strconv.FormatInt(exp, 10), sig, now) {
			t.Fatalf("scope %d not bound", i)
		}
	}
	for _, expiry := range []int64{now.Unix(), now.Add(-time.Second).Unix(), now.Add(assetDownloadTTL + time.Second).Unix()} {
		if verifyAssetDownload("ws", "asset", "version", "file", "actor", strconv.FormatInt(expiry, 10), assetDownloadSignature("ws", "asset", "version", "file", "actor", expiry), now) {
			t.Fatal("invalid lifetime accepted")
		}
	}
	if verifyAssetDownload("ws", "asset", "version", "file", "actor", strconv.FormatInt(exp, 10), strings.Repeat("z", 64), now) {
		t.Fatal("invalid signature accepted")
	}
}
func TestAssetDownloadCapabilityRechecksMembershipAndReceipt(t *testing.T) {
	f := newAssetTransferTest(t, "capability payload")
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.AssetTransfers = f.svc
	row := f.row(t)
	s := f.scope
	params := []string{"assetId", uuidToString(row.AssetID), "versionId", uuidToString(row.VersionID), "fileId", uuidToString(row.FileID)}
	var grant struct {
		Path string `json:"download_path"`
	}
	testutil.Call(t, h.MintAssetDownload, s.request("POST", "/download", s.member, nil, params...)).Want(200).JSON(&grant)
	u, err := url.Parse(grant.Path)
	if err != nil || !strings.HasSuffix(u.Path, "/signed-content") {
		t.Fatal("invalid grant path")
	}
	request := func(method, path string) *http.Request { return s.request(method, path, s.owner, nil, params...) }
	downloaded := testutil.Call(t, h.DownloadAssetFileWithCapability, request("GET", grant.Path)).Want(200)
	if downloaded.Body.String() != f.payload || downloaded.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("invalid signed download")
	}
	head := testutil.Call(t, h.DownloadAssetFileWithCapability, request("HEAD", grant.Path)).Want(200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD returned bytes")
	}
	testutil.Call(t, h.DownloadAssetFileWithCapability, request("GET", grant.Path+"&sig=duplicate")).Want(403)
	testutil.Call(t, h.DownloadAssetFileWithCapability, request("GET", grant.Path+"&other=unexpected")).Want(403)
	dbfx.Exec(t, "UPDATE asset_object_receipt SET detached_at=now() WHERE workspace_id=$1", s.ws)
	testutil.Call(t, h.DownloadAssetFileWithCapability, request("GET", grant.Path)).Want(404)
	dbfx.Exec(t, "UPDATE asset_object_receipt SET detached_at=NULL WHERE workspace_id=$1", s.ws)
	// The request's authenticated identity cannot replace the grant's live actor.
	dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", s.ws, s.member)
	testutil.Call(t, h.DownloadAssetFileWithCapability, request("GET", grant.Path)).Want(404)
}
func TestAssetUploadListingIsActorAndVersionScoped(t *testing.T) {
	f := newAssetTransferTest(t, "resumable")
	h := *testHandler
	h.AssetTransfers = f.svc
	row := f.row(t)
	s := f.scope
	path := "/asset-uploads?asset_id=" + uuidToString(row.AssetID) + "&version_id=" + uuidToString(row.VersionID)
	var page service.AssetPage[service.AssetUploadState]
	testutil.Call(t, h.ListAssetUploads, s.request("GET", path, s.member, nil)).Want(200).JSON(&page)
	if len(page.Items) != 1 || page.Items[0].ID != row.ID || page.Items[0].CompletedParts == nil {
		t.Fatalf("bad resume listing: %+v", page)
	}
	testutil.Call(t, h.ListAssetUploads, s.request("GET", path, s.owner, nil)).Want(200).JSON(&page)
	if len(page.Items) != 0 {
		t.Fatal("another actor's uploads disclosed")
	}
	testutil.Call(t, h.ListAssetUploads, s.request("GET", path+"&limit=101", s.member, nil)).Want(400)
	f.initialize(t)
	f.part(t)
	if _, err := f.complete(); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, h.ListAssetUploads, s.request("GET", path, s.member, nil)).Want(200).JSON(&page)
	if len(page.Items) != 0 {
		t.Fatal("completed transfer shown as resumable")
	}
}
