package mcptools

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestMCPTools_DiscoveryAndNoMulticaNaming(t *testing.T) {
	srv := httptest.NewServer(NewServer(Config{BackendBaseURL: "http://127.0.0.1:9"}))
	defer srv.Close()

	// Health check
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", resp.StatusCode)
	}

	t.Setenv(remotemcp.CustomMCPAllowedHostsEnv, "127.0.0.1")

	cases := []struct {
		path      string
		wantCount int
		wantTools []string
	}{
		{
			path:      "/mcp/annotation",
			wantCount: 9,
			wantTools: []string{
				"annotation_get_spec",
				"annotation_list_tasks",
				"annotation_get_task",
				"annotation_read_image",
				"annotation_propose_asset_import",
				"annotation_propose_task",
				"annotation_save_ai_draft",
				"annotation_find_matching_models",
				"annotation_propose_model_preannotate",
			},
		},
		{
			path:      "/mcp/assets",
			wantCount: 4,
			wantTools: []string{
				"asset_search",
				"asset_get",
				"asset_list_versions",
				"asset_get_lineage",
			},
		},
		{
			path:      "/mcp/data-processing",
			wantCount: 10,
			wantTools: []string{
				"data_list_local_entries",
				"data_probe_video",
				"data_analyze_dataset",
				"data_preview_merge",
				"data_propose_merge",
				"data_propose_augment",
				"data_propose_extract_frames",
				"data_propose_clean",
				"data_list_jobs",
				"data_get_job",
			},
		},
		{
			path:      "/mcp/training",
			wantCount: 11,
			wantTools: trainingToolNames,
		},
	}

	for _, tc := range cases {
		tools, digest, err := remotemcp.DiscoverCustomMCP(context.Background(), srv.URL+tc.path, nil)
		if err != nil {
			t.Fatalf("DiscoverCustomMCP(%s) failed: %v", tc.path, err)
		}
		if len(tools) != tc.wantCount {
			t.Fatalf("%s tool count = %d, want %d", tc.path, len(tools), tc.wantCount)
		}
		if digest == "" {
			t.Fatalf("%s digest is empty", tc.path)
		}
		found := map[string]remotemcp.Tool{}
		for _, tool := range tools {
			found[tool.Name] = tool
			if strings.Contains(strings.ToLower(tool.Name), "multica") {
				t.Errorf("tool %q must not contain multica", tool.Name)
			}
			if strings.Contains(strings.ToLower(tool.Description), "multica") {
				t.Errorf("tool %q description must not contain multica: %s", tool.Name, tool.Description)
			}
		}
		for _, want := range tc.wantTools {
			if _, ok := found[want]; !ok {
				t.Errorf("%s missing expected tool %q", tc.path, want)
			}
		}
	}
}

func TestMCPTools_InitializeReturnsSharedServiceNames(t *testing.T) {
	server := NewServer(Config{SharedSecret: "shared-secret"})
	cases := []struct {
		path string
		name string
	}{
		{path: "/mcp/annotation", name: "annotation"},
		{path: "/mcp/assets", name: "assets"},
		{path: "/mcp/data-processing", name: "data-processing"},
		{path: "/mcp/training", name: "training"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			))
			req.Header.Set("Authorization", "Bearer shared-secret")
			response := httptest.NewRecorder()
			server.ServeHTTP(response, req)
			if response.Code != http.StatusOK {
				t.Fatalf("initialize status = %d, want %d", response.Code, http.StatusOK)
			}

			var payload struct {
				Result struct {
					ServerInfo struct {
						Name string `json:"name"`
					} `json:"serverInfo"`
				} `json:"result"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode initialize response: %v", err)
			}
			if payload.Result.ServerInfo.Name != tc.name {
				t.Fatalf("serverInfo.name = %q, want %q", payload.Result.ServerInfo.Name, tc.name)
			}
		})
	}
}

func TestMCPTools_CallsProxyToBackend(t *testing.T) {
	taskID := uuid.New().String()
	wsID := uuid.New().String()
	assetID := uuid.New().String()
	versionID := uuid.New().String()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/"+taskID+"/harness/annotation":
			if r.Header.Get("Authorization") != "Bearer daemon-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			var req struct {
				Claim     harness.Claim   `json:"claim"`
				Tool      string          `json:"tool"`
				Arguments json.RawMessage `json:"arguments"`
			}
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				http.Error(w, `{"error":"invalid run request"}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"total_images":12}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/"+taskID+"/harness/annotation/image":
			var req struct {
				Claim  harness.Claim `json:"claim"`
				TaskID string        `json:"task_id"`
				ItemID string        `json:"item_id"`
			}
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				http.Error(w, `{"error":"invalid run request"}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"filename":"001.jpg","content_type":"image/jpeg","width":640,"height":480,"data_base64":"AAAA"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/"+wsID+"/assets":
			if r.Header.Get("Authorization") != "Bearer mat_agent_secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"asset":   map[string]any{"id": assetID, "name": "pcb-defects"},
						"version": map[string]any{"id": versionID, "files_managed": true},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	mcpSrv := httptest.NewServer(NewServer(Config{BackendBaseURL: backend.URL}))
	defer mcpSrv.Close()

	callRPC := func(path string, headers map[string]string, tool string, args map[string]any) map[string]any {
		t.Helper()
		payload := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": tool, "arguments": args},
		}
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, mcpSrv.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("call %s: %v", tool, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", tool, err)
		}
		return out["result"].(map[string]any)
	}

	// 1. Annotation tool
	res := callRPC("/mcp/annotation", map[string]string{
		HeaderTaskDaemonToken: "daemon-tok",
		HeaderTaskID:          taskID,
		HeaderTaskAttempt:     "1",
		HeaderTaskDispatched:  "2026-12-17T00:00:00Z",
	}, "annotation_get_spec", map[string]any{"asset_id": assetID, "version_id": versionID})
	if res["isError"].(bool) {
		t.Fatalf("annotation_get_spec unexpected error: %+v", res)
	}

	// 2. Annotation image read returns image block
	imgRes := callRPC("/mcp/annotation", map[string]string{
		HeaderTaskDaemonToken: "daemon-tok",
		HeaderTaskID:          taskID,
		HeaderTaskAttempt:     "1",
		HeaderTaskDispatched:  "2026-12-17T00:00:00Z",
	}, "annotation_read_image", map[string]any{"task_id": taskID, "item_id": uuid.New().String()})
	if imgRes["isError"].(bool) {
		t.Fatalf("annotation_read_image unexpected error: %+v", imgRes)
	}
	content := imgRes["content"].([]any)
	if len(content) != 2 || content[1].(map[string]any)["type"] != "image" {
		t.Fatalf("expected text + image content blocks, got %+v", content)
	}

	// 3. Asset search forwards mat_ token and adds page_url + all_files_managed
	assetRes := callRPC("/mcp/assets", map[string]string{
		HeaderWorkspaceID:    wsID,
		HeaderWorkspaceSlug:  "demo-ws",
		HeaderTaskAgentToken: "mat_agent_secret",
	}, "asset_search", map[string]any{"kind": "dataset"})
	if assetRes["isError"].(bool) {
		t.Fatalf("asset_search unexpected error: %+v", assetRes)
	}
	text := assetRes["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "/demo-ws/assets/"+assetID) || !strings.Contains(text, `"all_files_managed":true`) {
		t.Fatalf("asset_search response missing page_url or all_files_managed: %s", text)
	}
}
