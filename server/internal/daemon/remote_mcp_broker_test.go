package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
	"github.com/multica-ai/multica/server/pkg/remotemcp/remotemcptest"
)

func TestRemoteMCPProxyFiltersToolsAndInjectsCredential(t *testing.T) {
	fixture := remotemcptest.NewServer()
	defer fixture.Close()
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	canonical, err := canonicalRemoteMCPJSON(schema)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, _ := url.Parse(fixture.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: fixture.Client(), path: "/capability",
		credentialHeaders: http.Header{"Authorization": []string{"Bearer " + remotemcptest.Credential}},
		semaphore:         make(chan struct{}, remoteMCPMaxConcurrency), logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		connection: remotemcp.Connection{
			InstallationID: "installation", ContributionKey: "fixture",
			ApprovedTools: []remotemcp.Tool{{
				Name: "fixture.read", Description: "pinned", InputSchema: canonical,
				SchemaDigest: remotemcp.DigestBytes(canonical), Risk: "read",
			}},
		},
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "fixture.write") || !strings.Contains(response.Body.String(), "fixture.read") {
		t.Fatalf("filtered tools/list = %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "pinned") {
		t.Fatalf("tools/list did not preserve reviewed description: %s", response.Body.String())
	}

	writeSchema, err := canonicalRemoteMCPJSON(json.RawMessage(`{
		"type":"object",
		"required":["value"],
		"properties":{"value":{"type":"string"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	proxy.connection.ApprovedTools = append(proxy.connection.ApprovedTools, remotemcp.Tool{
		Name: "fixture.write", InputSchema: writeSchema, SchemaDigest: remotemcp.DigestBytes(writeSchema), Risk: "write",
	})
	writeRequest := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fixture.write","arguments":{"value":"broker-write"}}}`))
	writeResponse := httptest.NewRecorder()
	proxy.ServeHTTP(writeResponse, writeRequest)
	if writes := fixture.Writes(); len(writes) != 1 || writes[0] != "broker-write" {
		t.Fatalf("fixture writes = %#v, response = %s", writes, writeResponse.Body.String())
	}
}

func TestRemoteMCPProxyRejectsUnapprovedToolWithoutCallingUpstream(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore:  make(chan struct{}, remoteMCPMaxConcurrency),
		connection: remotemcp.Connection{ApprovedTools: []remotemcp.Tool{{Name: "allowed"}}},
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"denied","arguments":{"secret":"not logged"}}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if called || !strings.Contains(response.Body.String(), "not approved") {
		t.Fatalf("called=%v response=%s", called, response.Body.String())
	}
}

func TestRemoteMCPProxyPreservesAcceptedNotificationStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			t.Fatalf("upstream method = %s", request.Method)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", bytes.NewBufferString(
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
	))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusAccepted)
	}
	if response.Body.Len() != 0 {
		t.Fatalf("notification response body = %q, want empty", response.Body.String())
	}
}

func TestRemoteMCPProxyRechecksCredentialBeforeUpstreamCall(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		connection: remotemcp.Connection{
			ContributionID: "contribution", CredentialHeader: "Authorization",
			ApprovedTools: []remotemcp.Tool{{Name: "allowed"}},
		},
		resolveCredential: func(context.Context, string) (http.Header, error) {
			return nil, errors.New("revoked")
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"allowed","arguments":{}}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if called || !strings.Contains(response.Body.String(), "revoked or unavailable") {
		t.Fatalf("called=%v response=%s", called, response.Body.String())
	}
}

func TestRemoteMCPProxyLogsSafeRejectedRPCMethodAndReason(t *testing.T) {
	var logged bytes.Buffer
	proxy := &remoteMCPProxy{
		taskID:    "task-rejected",
		path:      "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger:    slog.New(slog.NewTextHandler(&logged, nil)),
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"secret":"private-param","authorization":"Bearer param-token"}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-32601`) {
		t.Fatalf("status=%d response=%s", response.Code, response.Body.String())
	}
	line := logged.String()
	for _, want := range []string{"rpc_method=resources/list", "reject_reason=method_not_allowed", "rpc_error_code=-32601"} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing %q in log %s", want, line)
		}
	}
	for _, secret := range []string{"private-param", "param-token", "Bearer", "params"} {
		if strings.Contains(line, secret) {
			t.Fatalf("broker log leaked %q: %s", secret, line)
		}
	}
}

func TestRemoteMCPProviderMatrixAndConfigMerge(t *testing.T) {
	for _, provider := range []string{"codex", "claude", "hermes", "qoder", "mcode"} {
		if !providerSupportsRemoteMCPBroker(provider) {
			t.Fatalf("provider %s must support Remote MCP", provider)
		}
	}
	if providerSupportsRemoteMCPBroker("deveco") {
		t.Fatal("unsupported provider was accepted")
	}
	merged, err := mergeTaskRemoteMCPConfig(
		json.RawMessage(`{"mcpServers":{"agent":{"command":"agent"}}}`),
		json.RawMessage(`{"mcpServers":{"plugin":{"type":"http","url":"http://127.0.0.1/mcp"}}}`),
	)
	if err != nil || !strings.Contains(string(merged), `"agent"`) || !strings.Contains(string(merged), `"plugin"`) {
		t.Fatalf("merge = %s, %v", merged, err)
	}
}

func TestDecodeRemoteMCPSSEData(t *testing.T) {
	raw, err := decodeRemoteMCPSSEData("text/event-stream; charset=utf-8", []byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1}\n\n"))
	if err != nil || string(raw) != `{"jsonrpc":"2.0","id":1}` {
		t.Fatalf("decodeRemoteMCPSSEData = %q, %v", raw, err)
	}
}

func TestSafeRemoteMCPNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{name: "empty method", got: safeRemoteMCPMethod(""), want: "[invalid]"},
		{name: "invalid method", got: safeRemoteMCPMethod("tools:call"), want: "[invalid]"},
		{name: "long method", got: safeRemoteMCPMethod(strings.Repeat("a", 65)), want: "[invalid]"},
		{name: "empty tool", got: safeRemoteMCPToolName(""), want: ""},
		{name: "invalid tool", got: safeRemoteMCPToolName("tool name"), want: "[invalid]"},
		{name: "long tool", got: safeRemoteMCPToolName(strings.Repeat("a", 129)), want: "[invalid]"},
		{name: "namespaced tool", got: safeRemoteMCPToolName("ns:tool"), want: "ns:tool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("got %q, want %q", tc.got, tc.want)
			}
		})
	}
}

type remoteMCPAuditCapture struct {
	events []capabilityAuditEvent
}

func (capture *remoteMCPAuditCapture) Record(event capabilityAuditEvent) {
	capture.events = append(capture.events, event)
}

func TestRemoteMCPEmptyToolNameDoesNotCreateAuditRecord(t *testing.T) {
	var logged bytes.Buffer
	audit := &remoteMCPAuditCapture{}
	proxy := &remoteMCPProxy{
		taskID: "task-empty-tool", path: "/capability", semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger: slog.New(slog.NewTextHandler(&logged, nil)), audit: audit,
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"","arguments":{"secret":"private-param"}}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if len(audit.events) != 0 {
		t.Fatalf("empty tool name generated audit records: %#v", audit.events)
	}
	line := logged.String()
	if !strings.Contains(line, "tool=\"\"") || strings.Contains(line, "tool=[invalid]") {
		t.Fatalf("empty tool name changed in broker log: %s", line)
	}
	if strings.Contains(line, "private-param") || strings.Contains(line, "params") {
		t.Fatalf("broker log leaked request params: %s", line)
	}
}

func TestRemoteMCPProxyLogsUpstreamHTTPStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	var logged bytes.Buffer
	proxy := &remoteMCPProxy{
		taskID: "task-status", endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency), logger: slog.New(slog.NewTextHandler(&logged, nil)),
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"private":"upstream-param-secret"}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	line := logged.String()
	for _, want := range []string{"result_class=remote_error", "reject_reason=upstream_http_error", "rpc_error_code=-32000", "upstream_status=403"} {
		if !strings.Contains(line, want) {
			t.Errorf("log omitted %q: %s", want, line)
		}
	}
	if strings.Contains(line, "upstream-param-secret") || strings.Contains(line, "params") {
		t.Fatalf("broker log leaked request params: %s", line)
	}
}

func TestRemoteMCPProxyLogsSafeRejectClassificationWithoutParams(t *testing.T) {
	schema, err := remotemcp.CompileToolSchema(json.RawMessage(`{"type":"object","required":["required"],"properties":{"required":{"type":"string"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	limitCounter := &atomic.Int64{}
	limitCounter.Store(1)
	for _, tc := range []struct {
		name          string
		body          string
		approvedTools []remotemcp.Tool
		schemas       map[string]*remotemcp.CompiledToolSchema
		limits        map[string]int64
		calls         map[string]*atomic.Int64
		class         string
		reason        string
		code          string
	}{
		{
			name: "denied policy", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"denied","arguments":{"secret":"private-param"}}}`,
			approvedTools: []remotemcp.Tool{{Name: "allowed"}}, class: "denied_policy", reason: "tool_not_approved", code: "-32602",
		},
		{
			name: "denied schema", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"allowed","arguments":{"secret":"private-param"}}}`,
			approvedTools: []remotemcp.Tool{{Name: "allowed"}}, schemas: map[string]*remotemcp.CompiledToolSchema{"allowed": schema},
			class: "denied_schema", reason: "arguments_schema_invalid", code: "-32602",
		},
		{
			name: "denied limit", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"allowed","arguments":{"secret":"private-param"}}}`,
			approvedTools: []remotemcp.Tool{{Name: "allowed"}}, limits: map[string]int64{"allowed": 1}, calls: map[string]*atomic.Int64{"allowed": limitCounter},
			class: "denied_limit", reason: "tool_max_calls_exceeded", code: "-32002",
		},
		{
			name: "invalid request", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"secret":"private-param"}`,
			class: "rejected", reason: "invalid_request", code: "-32600",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logged bytes.Buffer
			proxy := &remoteMCPProxy{
				taskID: "task-reject", path: "/capability", semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
				logger:          slog.New(slog.NewTextHandler(&logged, nil)),
				connection:      remotemcp.Connection{ApprovedTools: tc.approvedTools},
				compiledSchemas: tc.schemas, toolLimits: tc.limits, toolCalls: tc.calls,
			}
			request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(tc.body))
			response := httptest.NewRecorder()
			proxy.ServeHTTP(response, request)
			line := logged.String()
			for _, want := range []string{"result_class=" + tc.class, "reject_reason=" + tc.reason, "rpc_error_code=" + tc.code} {
				if !strings.Contains(line, want) {
					t.Errorf("log omitted %q: %s", want, line)
				}
			}
			if strings.Contains(line, "private-param") || strings.Contains(line, "params") {
				t.Fatalf("broker log leaked request params: %s", line)
			}
		})
	}
}
