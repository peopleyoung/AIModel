package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestOntologyMaterialsAreWorkspaceScopedImmutableSnapshots(t *testing.T) {
	const firstContent = "CREATE TABLE repair_order (id uuid PRIMARY KEY, status text);\n"
	const secondContent = "CREATE TABLE repair_order (id uuid PRIMARY KEY, status text, opened_at timestamptz);\n"
	createBody := map[string]any{
		"name":            "Repair order schema",
		"material_type":   "database_schema",
		"original_source": "Current production schema export",
		"source_version":  "release-2026-12",
		"code_nature":     "not_code",
		"access_scope":    "workspace",
		"content":         firstContent,
	}
	resp := authRequest(t, http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/ontology/materials", createBody)
	if resp.StatusCode != http.StatusCreated {
		body, _ := json.Marshal(createBody)
		t.Fatalf("create source material: status=%d body=%s request=%s", resp.StatusCode, respBody(t, resp), body)
	}
	var created struct {
		Material struct {
			ID             string `json:"id"`
			WorkspaceID    string `json:"workspace_id"`
			MaterialType   string `json:"material_type"`
			AccessScope    string `json:"access_scope"`
			LatestRevision int32  `json:"latest_revision"`
		} `json:"material"`
		Revision struct {
			Number  int32  `json:"revision"`
			SHA256  string `json:"sha256"`
			Content string `json:"content"`
		} `json:"revision"`
	}
	readJSON(t, resp, &created)
	if created.Material.ID == "" || created.Material.WorkspaceID != testWorkspaceID || created.Material.MaterialType != "database_schema" || created.Material.AccessScope != "workspace" || created.Material.LatestRevision != 1 {
		t.Fatalf("created material metadata = %+v", created.Material)
	}
	wantDigest := sha256.Sum256([]byte(firstContent))
	if created.Revision.Number != 1 || created.Revision.SHA256 != hex.EncodeToString(wantDigest[:]) || created.Revision.Content != firstContent {
		t.Fatalf("created revision = %+v", created.Revision)
	}
	materialID := created.Material.ID
	fx := testutil.New(testPool, testWorkspaceID, testUserID)
	fx.Cleanup(t, `DELETE FROM ontology_source_material WHERE workspace_id=$1 AND id=$2`, testWorkspaceID, materialID)
	fx.Cleanup(t, `DELETE FROM ontology_source_material_revision WHERE workspace_id=$1 AND material_id=$2`, testWorkspaceID, materialID)

	updateBody := map[string]any{
		"expected_revision": 1,
		"name":              "Repair order schema",
		"material_type":     "database_schema",
		"original_source":   "Current production schema export",
		"source_version":    "release-2026-12.1",
		"code_nature":       "not_code",
		"access_scope":      "workspace",
		"content":           secondContent,
	}
	resp = authRequest(t, http.MethodPut, "/api/workspaces/"+testWorkspaceID+"/ontology/materials/"+materialID, updateBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("append source revision: status=%d body=%s", resp.StatusCode, respBody(t, resp))
	}
	var updated struct {
		Material struct {
			LatestRevision int32 `json:"latest_revision"`
		} `json:"material"`
		Revision struct {
			Number int32  `json:"revision"`
			SHA256 string `json:"sha256"`
		} `json:"revision"`
	}
	readJSON(t, resp, &updated)
	secondDigest := sha256.Sum256([]byte(secondContent))
	if updated.Material.LatestRevision != 2 || updated.Revision.Number != 2 || updated.Revision.SHA256 != hex.EncodeToString(secondDigest[:]) {
		t.Fatalf("updated material = %+v", updated)
	}

	for revision, expected := range map[int]string{1: firstContent, 2: secondContent} {
		resp = authRequest(t, http.MethodGet, "/api/workspaces/"+testWorkspaceID+"/ontology/materials/"+materialID+"/revisions/"+strconv.Itoa(revision), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get revision %d: status=%d body=%s", revision, resp.StatusCode, respBody(t, resp))
		}
		var got struct {
			Revision int32  `json:"revision"`
			Content  string `json:"content"`
			SHA256   string `json:"sha256"`
		}
		readJSON(t, resp, &got)
		if got.Revision != int32(revision) || got.Content != expected {
			t.Fatalf("revision %d returned revision=%d content=%q", revision, got.Revision, got.Content)
		}
	}

	resp = authRequest(t, http.MethodGet, "/api/workspaces/"+testWorkspaceID+"/ontology/materials", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list source materials: status=%d body=%s", resp.StatusCode, respBody(t, resp))
	}
	var listed struct {
		Items []struct {
			ID             string `json:"id"`
			LatestRevision int32  `json:"latest_revision"`
			Content        string `json:"content"`
		} `json:"items"`
	}
	readJSON(t, resp, &listed)
	for _, item := range listed.Items {
		if item.ID == materialID {
			if item.LatestRevision != 2 || item.Content != "" {
				t.Fatalf("list item leaks content or misses latest revision: %+v", item)
			}
			return
		}
	}
	t.Fatalf("material %s missing from workspace list", materialID)
}

func TestOntologyMaterialsRejectInvalidAndOversizedSnapshots(t *testing.T) {
	base := map[string]any{
		"name":            "Current implementation",
		"material_type":   "code",
		"original_source": "Source submitted by maintainer",
		"source_version":  "main@abc123",
		"code_nature":     "current",
		"access_scope":    "workspace",
		"content":         "func Run() {}",
	}
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "code nature required", mutate: func(body map[string]any) { delete(body, "code_nature") }},
		{name: "unknown source type", mutate: func(body map[string]any) { body["material_type"] = "remote_url" }},
		{name: "unknown access scope", mutate: func(body map[string]any) { body["access_scope"] = "public" }},
		{name: "empty content rejected", mutate: func(body map[string]any) { body["content"] = "  " }},
		{name: "oversized content rejected", mutate: func(body map[string]any) { body["content"] = strings.Repeat("x", (1<<20)+1) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := make(map[string]any, len(base))
			for key, value := range base {
				body[key] = value
			}
			tc.mutate(body)
			resp := authRequest(t, http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/ontology/materials", body)
			if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusRequestEntityTooLarge && resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("invalid source material status=%d body=%s", resp.StatusCode, respBody(t, resp))
			}
			resp.Body.Close()
		})
	}
}

func respBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}
