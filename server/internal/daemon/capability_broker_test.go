package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

type memoryAuditSink struct {
	mu     sync.Mutex
	events []capabilityAuditEvent
}

func (m *memoryAuditSink) Record(ev capabilityAuditEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, ev)
}

func (m *memoryAuditSink) list() []capabilityAuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]capabilityAuditEvent, len(m.events))
	copy(out, m.events)
	return out
}

func postMCPJSONRPC(t *testing.T, endpoint string, body any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	resp, err := http.Post(endpoint, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("post rpc: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode rpc response: %v", err)
	}
	return out
}

func TestCustomHTTPMCPBrokerEnforcesSchemaMaxCallsDriftAndAudit(t *testing.T) {
	t.Setenv(remotemcp.CustomMCPAllowedHostsEnv, "127.0.0.1")

	var upstreamCalls atomic.Int64
	var drifted atomic.Bool
	defectSchema := json.RawMessage(`{"additionalProperties":false,"properties":{"image_id":{"minLength":1,"type":"string"}},"required":["image_id"],"type":"object"}`)
	driftedSchema := json.RawMessage(`{"properties":{"image_id":{"type":"number"}},"type":"object"}`)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Upstream-Secret") != "live-secret-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			schema := defectSchema
			if drifted.Load() {
				schema = driftedSchema
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{
					{"name": "detect_defects", "description": "Detect defects", "inputSchema": schema},
					{"name": "hidden_admin", "description": "Unapproved", "inputSchema": json.RawMessage(`{"type":"object"}`)},
				}},
			})
		case "tools/call":
			upstreamCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}},
			})
		}
	}))
	defer upstream.Close()

	toolSetDigest, err := remotemcp.ToolSetDigest([]remotemcp.Tool{{Name: "detect_defects", SchemaDigest: remotemcp.DigestBytes(defectSchema)}})
	if err != nil {
		t.Fatalf("ToolSetDigest failed: %v", err)
	}
	conn := remotemcp.Connection{
		ContributionID:   remotemcp.WorkspaceMCPContributionPrefix + "11111111-2222-3333-4444-555555555555",
		ContributionKey:  "pcb-vision-mcp",
		ServerName:       "pcb-vision-mcp",
		Endpoint:         upstream.URL,
		Transport:        "http",
		ProtocolVersions: remotemcp.SupportedProtocolVersions(),
		ApprovedTools: []remotemcp.Tool{
			{
				Name:         "detect_defects",
				Description:  "Detect defects",
				InputSchema:  defectSchema,
				SchemaDigest: remotemcp.DigestBytes(defectSchema),
				MaxCalls:     2,
			},
		},
		ToolSchemaDigest: toolSetDigest,
		FailurePolicy:    "fail_closed",
	}

	sink := &memoryAuditSink{}
	resolveCred := func(_ context.Context, _ string) (http.Header, error) {
		h := make(http.Header)
		h.Set("X-Upstream-Secret", "live-secret-1")
		return h, nil
	}

	rawCfg, _, brokerSet, err := startTaskRemoteMCPBrokersWithAudit(context.Background(), context.Background(), "task-1", "native", []remotemcp.Connection{conn}, resolveCred, nil, sink)
	if err != nil {
		t.Fatalf("startTaskRemoteMCPBrokersWithAudit failed: %v", err)
	}
	defer brokerSet.Close()

	var parsed struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(rawCfg, &parsed); err != nil {
		t.Fatalf("unmarshal broker config: %v", err)
	}
	wantKey := agentpolicy.CustomMCPServerKey("pcb-vision-mcp", "11111111-2222-3333-4444-555555555555")
	brokerURL := parsed.MCPServers[wantKey].URL
	if brokerURL == "" {
		t.Fatalf("expected server key %q in %+v", wantKey, parsed.MCPServers)
	}

	// 1. Unapproved tool denied before upstream.
	res := postMCPJSONRPC(t, brokerURL, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "hidden_admin", "arguments": map[string]any{}},
	})
	if res["error"] == nil || upstreamCalls.Load() != 0 {
		t.Fatalf("expected unapproved tool denied without upstream hit, res=%+v calls=%d", res, upstreamCalls.Load())
	}

	// 2. Invalid schema arguments denied with -32602 without hitting upstream.
	res = postMCPJSONRPC(t, brokerURL, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "detect_defects", "arguments": map[string]any{"extra": "bad"}},
	})
	if res["error"] == nil || upstreamCalls.Load() != 0 {
		t.Fatalf("expected schema-invalid call denied without upstream hit, res=%+v calls=%d", res, upstreamCalls.Load())
	}

	// 3. Valid calls allowed up to max_calls=2; 3rd call rejected with -32002.
	for i := 0; i < 2; i++ {
		res = postMCPJSONRPC(t, brokerURL, map[string]any{
			"jsonrpc": "2.0", "id": 10 + i, "method": "tools/call",
			"params": map[string]any{"name": "detect_defects", "arguments": map[string]any{"image_id": "img-1"}},
		})
		if res["error"] != nil {
			t.Fatalf("expected valid call #%d to succeed, got %+v", i+1, res)
		}
	}
	res = postMCPJSONRPC(t, brokerURL, map[string]any{
		"jsonrpc": "2.0", "id": 12, "method": "tools/call",
		"params": map[string]any{"name": "detect_defects", "arguments": map[string]any{"image_id": "img-1"}},
	})
	if res["error"] == nil || upstreamCalls.Load() != 2 {
		t.Fatalf("expected 3rd call denied by max_calls=2, res=%+v calls=%d", res, upstreamCalls.Load())
	}

	// 4. Schema drift on tools/list returns -32004 and logs denied_drift.
	drifted.Store(true)
	res = postMCPJSONRPC(t, brokerURL, map[string]any{
		"jsonrpc": "2.0", "id": 20, "method": "tools/list", "params": map[string]any{},
	})
	if res["error"] == nil {
		t.Fatalf("expected drifted tools/list to fail with -32004, got %+v", res)
	}

	statuses := map[string]int{}
	for _, ev := range sink.list() {
		statuses[ev.Status]++
	}
	for _, want := range []string{"denied_policy", "denied_schema", "allowed", "denied_limit", "denied_drift"} {
		if statuses[want] == 0 {
			t.Errorf("expected audit status %q in %+v", want, statuses)
		}
	}
}

func TestBuiltinDataAnnotationPlatformEnforcesSchemaMaxCallsAndAudit(t *testing.T) {
	policy, ok := agentpolicy.Lookup(agentpolicy.PolicyDataAnnotationV1)
	if !ok {
		t.Fatal("missing data-annotation-v1 builtin")
	}
	// Tighten list_workspace_members to max_calls=1 for limit test.
	found := false
	for i := range policy.AllowedBuiltinTools {
		if policy.AllowedBuiltinTools[i].Name == "list_workspace_members" {
			policy.AllowedBuiltinTools[i].MaxCalls = 1
			found = true
		}
	}
	if !found {
		policy.AllowedBuiltinTools = append(policy.AllowedBuiltinTools, agentpolicy.ToolGrant{Name: "list_workspace_members", MaxCalls: 1})
	}
	snap, err := agentpolicy.BuildSnapshot(policy, "rev-builtin-audit", "")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer apiServer.Close()

	sink := &memoryAuditSink{}
	task := Task{
		ID:               "task-builtin-1",
		WorkspaceID:      "ws-1",
		CapabilityPolicy: &snap,
	}
	rawCfg, platform, err := startTaskHarnessPlatformWithAudit(context.Background(), task, NewClient(apiServer.URL), apiServer.URL, map[string]string{"MULTICA_TOKEN": "mat_test_tok"}, t.TempDir(), harness.Config{}, sink)
	if err != nil {
		t.Fatalf("startTaskHarnessPlatformWithAudit failed: %v", err)
	}
	defer platform.Close()

	var parsed struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal(rawCfg, &parsed)
	platformURL := parsed.MCPServers[agentpolicy.BuiltinMCPServerName].URL

	// 1. Disallowed generic multica_request is rejected & audited as denied_policy.
	_ = postMCPJSONRPC(t, platformURL, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "multica_request", "arguments": map[string]any{"method": "GET", "path": "/api/issues"}},
	})

	// 2. Builtin annotation_read_image with invalid args (missing required task_id/item_id) is rejected with -32602 & denied_schema!
	res := postMCPJSONRPC(t, platformURL, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "annotation_read_image", "arguments": map[string]any{"unexpected_field": 123}},
	})
	if res["error"] == nil {
		t.Fatalf("expected schema validation error for annotation_read_image, got %+v", res)
	}

	// 3. Builtin list_workspace_members succeeds on 1st call, denied_limit on 2nd call.
	res = postMCPJSONRPC(t, platformURL, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "list_workspace_members", "arguments": map[string]any{}},
	})
	if res["error"] != nil {
		t.Fatalf("expected 1st list_workspace_members call to succeed, got %+v", res)
	}
	res = postMCPJSONRPC(t, platformURL, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "list_workspace_members", "arguments": map[string]any{}},
	})
	if res["error"] == nil {
		t.Fatalf("expected 2nd list_workspace_members call to fail max_calls=1, got %+v", res)
	}

	statuses := map[string]int{}
	for _, ev := range sink.list() {
		if ev.ServerName != agentpolicy.BuiltinMCPServerName {
			t.Errorf("expected server_name=%s, got %q", agentpolicy.BuiltinMCPServerName, ev.ServerName)
		}
		statuses[ev.Status]++
	}
	for _, want := range []string{"denied_policy", "denied_schema", "allowed", "denied_limit"} {
		if statuses[want] == 0 {
			t.Errorf("expected builtin audit status %q in %+v", want, statuses)
		}
	}
}

func TestTrustedPlatformMCPHeaderInjection_DoesNotLeakToThirdParty(t *testing.T) {
	base := "http://annotation-mcp.example.test:23000"
	raw := json.RawMessage(`{
		"mcpServers": {
			"annotation": {"type": "http", "url": "http://annotation-mcp.example.test:23000/mcp/annotation"},
			"external-vendor": {"type": "http", "url": "https://vendor.example.com/mcp/annotation"}
		}
	}`)
	task := Task{
		ID:                   "task-1",
		Attempt:              2,
		DispatchedAt:         "2026-12-17T00:00:00Z",
		WorkspaceID:          "ws-1",
		WorkspaceSlug:        "demo",
		RemoteMCPDaemonToken: "daemon-secret",
	}
	out, err := injectTrustedPlatformMCPHeaders(raw, base, task, map[string]string{"MULTICA_TOKEN": "mat_secret"})
	if err != nil {
		t.Fatalf("injectTrustedPlatformMCPHeaders: %v", err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc.MCPServers["annotation"].Headers["X-Task-Daemon-Token"] != "daemon-secret" {
		t.Fatalf("expected trusted platform server to receive X-Task-Daemon-Token, got %+v", doc.MCPServers["annotation"].Headers)
	}
	if doc.MCPServers["annotation"].Headers["X-Task-Agent-Token"] != "mat_secret" {
		t.Fatalf("expected trusted platform server to receive X-Task-Agent-Token, got %+v", doc.MCPServers["annotation"].Headers)
	}
	if len(doc.MCPServers["external-vendor"].Headers) != 0 {
		t.Fatalf("third-party server must NEVER receive task tokens, got %+v", doc.MCPServers["external-vendor"].Headers)
	}
}
