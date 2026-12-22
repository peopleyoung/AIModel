package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	"github.com/multica-ai/multica/server/pkg/mcptools"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const (
	remoteMCPMaxRequestBytes = 1 << 20
	remoteMCPMaxCalls        = 256
	remoteMCPMaxConcurrency  = 8
)

type remoteMCPBrokerSet struct {
	servers   []*http.Server
	listeners []net.Listener
	once      sync.Once
}

type remoteMCPCredentialResolver func(context.Context, string) (http.Header, error)

func (set *remoteMCPBrokerSet) Close() {
	if set == nil {
		return
	}
	set.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		for _, server := range set.servers {
			_ = server.Shutdown(ctx)
		}
		for _, listener := range set.listeners {
			_ = listener.Close()
		}
	})
}

type remoteMCPBrokerOptions struct {
	audit          capabilityAuditSink
	trustedBaseURL string
	trustedHeaders http.Header
}

func startTaskRemoteMCPBrokers(setupCtx, lifetimeCtx context.Context, taskID, provider string, connections []remotemcp.Connection, resolveCredential remoteMCPCredentialResolver, logger *slog.Logger) (json.RawMessage, []string, *remoteMCPBrokerSet, error) {
	return startTaskRemoteMCPBrokersWithOptions(setupCtx, lifetimeCtx, taskID, provider, connections, resolveCredential, logger, remoteMCPBrokerOptions{})
}

func startTaskRemoteMCPBrokersWithAudit(setupCtx, lifetimeCtx context.Context, taskID, provider string, connections []remotemcp.Connection, resolveCredential remoteMCPCredentialResolver, logger *slog.Logger, audit capabilityAuditSink) (json.RawMessage, []string, *remoteMCPBrokerSet, error) {
	return startTaskRemoteMCPBrokersWithOptions(setupCtx, lifetimeCtx, taskID, provider, connections, resolveCredential, logger, remoteMCPBrokerOptions{audit: audit})
}

func startTaskRemoteMCPBrokersWithOptions(setupCtx, lifetimeCtx context.Context, taskID, provider string, connections []remotemcp.Connection, resolveCredential remoteMCPCredentialResolver, logger *slog.Logger, opts remoteMCPBrokerOptions) (json.RawMessage, []string, *remoteMCPBrokerSet, error) {
	audit := opts.audit
	if len(connections) == 0 {
		return nil, nil, nil, nil
	}
	set := &remoteMCPBrokerSet{}
	servers := map[string]any{}
	diagnostics := make([]string, 0)
	for _, connection := range connections {
		if !providerSupportsRemoteMCPBroker(provider) {
			message := fmt.Sprintf("Remote MCP %s is incompatible with provider %s", connection.ContributionKey, provider)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			set.Close()
			return nil, diagnostics, nil, errors.New(message)
		}
		isCustomWorkspace := strings.HasPrefix(connection.ContributionID, remotemcp.WorkspaceMCPContributionPrefix)
		needsCredentialResolve := isCustomWorkspace || connection.CredentialHeader != ""
		headers := make(http.Header)
		if needsCredentialResolve && resolveCredential != nil {
			resolvedHeaders, resolveErr := resolveCredential(setupCtx, connection.ContributionID)
			if resolveErr != nil {
				message := fmt.Sprintf("Remote MCP %s credential is unavailable", connection.ContributionKey)
				if connection.FailurePolicy == "optional" {
					diagnostics = append(diagnostics, message)
					continue
				}
				set.Close()
				return nil, diagnostics, nil, fmt.Errorf("%s: %w", message, resolveErr)
			}
			headers = resolvedHeaders
		} else if needsCredentialResolve {
			message := fmt.Sprintf("Remote MCP %s credential resolver is unavailable", connection.ContributionKey)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			set.Close()
			return nil, diagnostics, nil, errors.New(message)
		}

		var (
			discovered []remotemcp.Tool
			endpoint   *url.URL
			httpClient *http.Client
			err        error
		)
		if isCustomWorkspace {
			discovered, _, err = remotemcp.DiscoverCustomMCP(setupCtx, connection.Endpoint, headers)
			if err == nil {
				err = validatePinnedRemoteMCPTools(connection.ApprovedTools, discovered)
			}
			if err == nil {
				var allowPrivate bool
				endpoint, allowPrivate, err = remotemcp.ValidateCustomMCPEndpoint(setupCtx, connection.Endpoint, nil)
				if err == nil {
					httpClient = remotemcp.NewCustomMCPHTTPClient(endpoint, allowPrivate)
				}
			}
		} else {
			discovered, _, err = remotemcp.Discover(setupCtx, connection.Endpoint, connection.EndpointAllowedHosts, connection.ProtocolVersions, headers)
			if err == nil {
				err = validatePinnedRemoteMCPTools(connection.ApprovedTools, discovered)
			}
			if err == nil {
				endpoint, err = remotemcp.ValidatePublicHTTPSEndpoint(setupCtx, connection.Endpoint, connection.EndpointAllowedHosts, nil)
				if err == nil {
					httpClient = remotemcp.NewSecureHTTPClient(endpoint)
				}
			}
		}
		if err != nil {
			message := fmt.Sprintf("Remote MCP %s failed startup validation", connection.ContributionKey)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			set.Close()
			return nil, diagnostics, nil, fmt.Errorf("%s: %w", message, err)
		}

		compiledSchemas := make(map[string]*remotemcp.CompiledToolSchema, len(connection.ApprovedTools))
		toolCalls := make(map[string]*atomic.Int64, len(connection.ApprovedTools))
		toolLimits := make(map[string]int64, len(connection.ApprovedTools))
		toolDigests := make(map[string]string, len(connection.ApprovedTools))
		for _, tool := range connection.ApprovedTools {
			compiled, compileErr := remotemcp.CompileToolSchema(tool.InputSchema)
			if compileErr != nil {
				set.Close()
				return nil, diagnostics, nil, fmt.Errorf("compile schema for Remote MCP tool %q: %w", tool.Name, compileErr)
			}
			compiledSchemas[tool.Name] = compiled
			toolCalls[tool.Name] = &atomic.Int64{}
			if tool.MaxCalls > 0 {
				toolLimits[tool.Name] = int64(tool.MaxCalls)
			}
			toolDigests[tool.Name] = tool.SchemaDigest
		}

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			set.Close()
			return nil, diagnostics, nil, fmt.Errorf("listen for Remote MCP broker: %w", err)
		}
		pathToken, err := randomBrokerToken()
		if err != nil {
			_ = listener.Close()
			set.Close()
			return nil, diagnostics, nil, err
		}
		var trustedHeaders http.Header
		if isCustomWorkspace && len(opts.trustedHeaders) > 0 && isTrustedPlatformMCPEndpoint(endpoint, opts.trustedBaseURL) {
			trustedHeaders = opts.trustedHeaders.Clone()
		}
		proxy := &remoteMCPProxy{
			taskID:            taskID,
			connection:        connection,
			endpoint:          endpoint,
			client:            httpClient,
			credentialHeaders: headers,
			trustedHeaders:    trustedHeaders,
			resolveCredential: resolveCredential,
			alwaysResolveCred: needsCredentialResolve,
			path:              "/" + pathToken,
			semaphore:         make(chan struct{}, remoteMCPMaxConcurrency),
			compiledSchemas:   compiledSchemas,
			toolCalls:         toolCalls,
			toolLimits:        toolLimits,
			toolDigests:       toolDigests,
			audit:             audit,
			logger:            logger,
		}
		server := &http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second}
		set.servers = append(set.servers, server)
		set.listeners = append(set.listeners, listener)
		go func() {
			if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && logger != nil {
				logger.Warn("Remote MCP broker stopped unexpectedly", "task_id", taskID, "contribution", connection.ContributionKey, "error", serveErr)
			}
		}()
		name := remoteMCPServerName(connection)
		servers[name] = map[string]any{
			"type": "http",
			"url":  "http://" + listener.Addr().String() + proxy.path,
		}
	}
	if len(servers) == 0 {
		set.Close()
		return nil, diagnostics, nil, nil
	}
	go func() {
		<-lifetimeCtx.Done()
		set.Close()
	}()
	raw, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		set.Close()
		return nil, diagnostics, nil, err
	}
	return raw, diagnostics, set, nil
}

func providerSupportsRemoteMCPBroker(provider string) bool {
	switch provider {
	case "native", "codex", "claude", "hermes", "qoder", "mcode":
		return true
	default:
		return false
	}
}

func validatePinnedRemoteMCPTools(approved, discovered []remotemcp.Tool) error {
	available := make(map[string]remotemcp.Tool, len(discovered))
	for _, tool := range discovered {
		available[tool.Name] = tool
	}
	for _, pinned := range approved {
		current, ok := available[pinned.Name]
		if !ok {
			return fmt.Errorf("approved tool %q is missing", pinned.Name)
		}
		if current.SchemaDigest != pinned.SchemaDigest {
			return fmt.Errorf("approved tool %q schema drifted", pinned.Name)
		}
	}
	return nil
}

func randomBrokerToken() (string, error) {
	value := make([]byte, 24)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func remoteMCPServerName(connection remotemcp.Connection) string {
	if strings.HasPrefix(connection.ContributionID, remotemcp.WorkspaceMCPContributionPrefix) {
		serverID := strings.TrimPrefix(connection.ContributionID, remotemcp.WorkspaceMCPContributionPrefix)
		name := connection.ServerName
		if name == "" {
			name = connection.ContributionKey
		}
		return agentpolicy.CustomMCPServerKey(name, serverID)
	}
	name := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.ToLower(connection.ContributionKey))
	suffix := strings.ReplaceAll(connection.ContributionID, "-", "")
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	return "plugin-" + name + "-" + suffix
}

type remoteMCPProxy struct {
	taskID            string
	connection        remotemcp.Connection
	endpoint          *url.URL
	client            *http.Client
	credentialHeaders http.Header
	trustedHeaders    http.Header
	resolveCredential remoteMCPCredentialResolver
	alwaysResolveCred bool
	path              string
	semaphore         chan struct{}
	calls             atomic.Int64
	compiledSchemas   map[string]*remotemcp.CompiledToolSchema
	toolCalls         map[string]*atomic.Int64
	toolLimits        map[string]int64
	toolDigests       map[string]string
	audit             capabilityAuditSink
	logger            *slog.Logger
}

type remoteMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (proxy *remoteMCPProxy) emitAudit(toolName, schemaDigest, argsSHA, argsPreview, status, errorCode string, started time.Time) {
	if proxy.audit == nil || toolName == "" {
		return
	}
	serverName := proxy.connection.ServerName
	if serverName == "" {
		serverName = proxy.connection.ContributionKey
	}
	serverID := strings.TrimPrefix(proxy.connection.ContributionID, remotemcp.WorkspaceMCPContributionPrefix)
	if serverID == proxy.connection.ContributionID {
		serverID = ""
	}
	proxy.audit.Record(capabilityAuditEvent{
		ServerID:         serverID,
		ServerName:       serverName,
		ToolName:         toolName,
		SchemaDigest:     schemaDigest,
		ArgumentsSHA256:  argsSHA,
		ArgumentsPreview: argsPreview,
		Status:           status,
		ErrorCode:        errorCode,
		DurationMs:       int32(time.Since(started).Milliseconds()),
	})
}

func (proxy *remoteMCPProxy) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	started := time.Now()
	toolName := ""
	rpcMethod := ""
	rejectReason := ""
	rpcErrorCode := 0
	hasRPCErrorCode := false
	upstreamStatus := 0
	argsSHA := ""
	argsPreview := ""
	schemaDigest := ""
	resultClass := "rejected"
	defer func() {
		if proxy.logger != nil {
			fields := []any{
				"task_id", proxy.taskID,
				"installation_id", proxy.connection.InstallationID,
				"contribution", proxy.connection.ContributionKey,
				"tool", toolName,
				"rpc_method", rpcMethod,
				"duration_ms", time.Since(started).Milliseconds(),
				"result_class", resultClass,
			}
			if rejectReason != "" {
				fields = append(fields, "reject_reason", rejectReason)
			}
			if hasRPCErrorCode {
				fields = append(fields, "rpc_error_code", rpcErrorCode)
			}
			if upstreamStatus != 0 {
				fields = append(fields, "upstream_status", upstreamStatus)
			}
			proxy.logger.Info("Remote MCP broker call", fields...)
		}
	}()
	rpcRequest := remoteMCPRequest{}
	reject := func(reason string, code int, message string) {
		rejectReason = reason
		rpcErrorCode = code
		hasRPCErrorCode = true
		writeRemoteMCPError(w, rpcRequest.ID, code, message)
	}
	if request.URL.Path != proxy.path || request.Method != http.MethodPost {
		rejectReason = "invalid_endpoint"
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if proxy.calls.Add(1) > remoteMCPMaxCalls {
		reject("task_call_limit_exceeded", -32002, "Remote MCP task call limit exceeded")
		return
	}
	select {
	case proxy.semaphore <- struct{}{}:
		defer func() { <-proxy.semaphore }()
	default:
		reject("concurrency_limit_exceeded", -32003, "Remote MCP concurrency limit exceeded")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(request.Body, remoteMCPMaxRequestBytes+1))
	if err != nil || len(raw) > remoteMCPMaxRequestBytes {
		reject("invalid_request", -32600, "Remote MCP request is invalid")
		return
	}
	if err := json.Unmarshal(raw, &rpcRequest); err != nil || rpcRequest.JSONRPC != "2.0" {
		reject("invalid_request", -32600, "Remote MCP request is invalid")
		return
	}
	rpcMethod = safeRemoteMCPMethod(rpcRequest.Method)
	if !allowedRemoteMCPMethod(rpcRequest.Method) {
		reject("method_not_allowed", -32601, "Only approved Remote MCP tools are available")
		return
	}
	if rpcRequest.Method == "tools/call" {
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(rpcRequest.Params, &params); err != nil {
			reject("invalid_tool_parameters", -32602, "Remote MCP tool call parameters are invalid")
			return
		}
		toolName = safeRemoteMCPToolName(params.Name)
		argsSHA, argsPreview = remotemcp.RedactAndPreviewArguments(params.Arguments)
		if !proxy.toolApproved(params.Name) {
			resultClass = "denied_policy"
			proxy.emitAudit(toolName, "", argsSHA, argsPreview, "denied_policy", "tool_not_approved", started)
			reject("tool_not_approved", -32602, "Remote MCP tool is not approved")
			return
		}
		schemaDigest = proxy.toolDigests[params.Name]
		if validator := proxy.compiledSchemas[params.Name]; validator != nil {
			if valErr := validator.ValidateArguments(params.Arguments); valErr != nil {
				resultClass = "denied_schema"
				proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "denied_schema", "arguments_schema_invalid", started)
				reject("arguments_schema_invalid", -32602, fmt.Sprintf("Remote MCP tool %q arguments failed schema validation: %v", params.Name, valErr))
				return
			}
		}
		if limit, hasLimit := proxy.toolLimits[params.Name]; hasLimit && limit > 0 {
			if counter := proxy.toolCalls[params.Name]; counter != nil && counter.Add(1) > limit {
				resultClass = "denied_limit"
				proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "denied_limit", "tool_max_calls_exceeded", started)
				reject("tool_max_calls_exceeded", -32002, fmt.Sprintf("Remote MCP tool %q exceeded max_calls (%d)", params.Name, limit))
				return
			}
		}
	}
	upstream, err := http.NewRequestWithContext(request.Context(), http.MethodPost, proxy.endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		reject("request_build_failed", -32603, "Remote MCP request failed")
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Accept", "application/json, text/event-stream")
	for _, header := range []string{"Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID"} {
		if value := request.Header.Get(header); value != "" {
			upstream.Header.Set(header, value)
		}
	}
	credentialHeaders := proxy.credentialHeaders
	if (proxy.alwaysResolveCred || proxy.connection.CredentialHeader != "") && proxy.resolveCredential != nil {
		credentialHeaders, err = proxy.resolveCredential(request.Context(), proxy.connection.ContributionID)
		if err != nil {
			resultClass = "credential_revoked"
			proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "credential_revoked", "credential_unavailable", started)
			reject("credential_unavailable", -32005, "Remote MCP credential is revoked or unavailable")
			return
		}
	}
	for key, values := range credentialHeaders {
		for _, value := range values {
			upstream.Header.Add(key, value)
		}
	}
	for key, values := range proxy.trustedHeaders {
		if len(values) > 0 {
			upstream.Header.Set(key, values[0])
		}
	}
	response, err := proxy.client.Do(upstream)
	if err != nil {
		resultClass = "remote_error"
		proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "upstream_error", "upstream_request_failed", started)
		reject("upstream_unavailable", -32000, "Remote MCP service is unavailable")
		return
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, remotemcp.MaxResponseBytes+1))
	if err != nil || len(responseBody) > remotemcp.MaxResponseBytes {
		resultClass = "remote_error"
		proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "upstream_error", "response_too_large", started)
		reject("response_too_large", -32001, "Remote MCP response exceeded the allowed limit")
		return
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		upstreamStatus = response.StatusCode
		resultClass = "remote_error"
		proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "upstream_error", fmt.Sprintf("http_%d", response.StatusCode), started)
		reject("upstream_http_error", -32000, "Remote MCP service returned an error")
		return
	}
	if rpcRequest.Method == "tools/list" {
		responseBody, err = decodeRemoteMCPSSEData(response.Header.Get("Content-Type"), responseBody)
		if err != nil {
			resultClass = "remote_error"
			reject("invalid_upstream_response", -32000, "Remote MCP service returned an invalid response")
			return
		}
		responseBody, err = proxy.filterToolsListResponse(responseBody)
		if err != nil {
			resultClass = "schema_drift"
			proxy.emitAudit("tools/list", proxy.connection.ToolSchemaDigest, "", "", "denied_drift", "schema_digest_mismatch", started)
			reject("schema_drift", -32004, "Remote MCP tool schema changed and requires review")
			return
		}
		w.Header().Set("Content-Type", "application/json")
	} else if contentType := response.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	for _, header := range []string{"Mcp-Session-Id", "Mcp-Protocol-Version"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(responseBody)
	resultClass = "success"
	if rpcRequest.Method == "tools/call" {
		proxy.emitAudit(toolName, schemaDigest, argsSHA, argsPreview, "allowed", "", started)
	}
}

func decodeRemoteMCPSSEData(contentType string, raw []byte) ([]byte, error) {
	if !strings.HasPrefix(strings.ToLower(contentType), "text/event-stream") {
		return raw, nil
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("data:")) {
			data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
			if len(data) > 0 {
				return data, nil
			}
		}
	}
	return nil, errors.New("Remote MCP SSE response contained no data")
}

func allowedRemoteMCPMethod(method string) bool {
	switch method {
	case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "tools/call":
		return true
	default:
		return false
	}
}

func safeRemoteMCPMethod(method string) string {
	if method == "" || len(method) > 64 {
		return "[invalid]"
	}
	for _, r := range method {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == '/') {
			return "[invalid]"
		}
	}
	return method
}

func safeRemoteMCPToolName(name string) string {
	if name == "" {
		return ""
	}
	if len(name) > 128 {
		return "[invalid]"
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == '/' || r == ':') {
			return "[invalid]"
		}
	}
	return name
}

func (proxy *remoteMCPProxy) toolApproved(name string) bool {
	for _, tool := range proxy.connection.ApprovedTools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func (proxy *remoteMCPProxy) filterToolsListResponse(raw []byte) ([]byte, error) {
	var response map[string]json.RawMessage
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(response["result"], &result); err != nil {
		return nil, err
	}
	var tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(result["tools"], &tools); err != nil {
		return nil, err
	}
	byName := make(map[string]json.RawMessage, len(tools))
	for _, tool := range tools {
		canonical, err := canonicalRemoteMCPJSON(tool.InputSchema)
		if err != nil {
			return nil, err
		}
		byName[tool.Name] = canonical
	}
	pinned := append([]remotemcp.Tool(nil), proxy.connection.ApprovedTools...)
	sort.Slice(pinned, func(i, j int) bool { return pinned[i].Name < pinned[j].Name })
	filtered := make([]map[string]any, 0, len(pinned))
	for _, tool := range pinned {
		current, ok := byName[tool.Name]
		if !ok || remotemcp.DigestBytes(current) != tool.SchemaDigest {
			return nil, errors.New("tool schema drift")
		}
		filtered = append(filtered, map[string]any{
			"name": tool.Name, "description": tool.Description, "inputSchema": json.RawMessage(current),
		})
	}
	result["tools"], _ = json.Marshal(filtered)
	response["result"], _ = json.Marshal(result)
	return json.Marshal(response)
}

func canonicalRemoteMCPJSON(raw json.RawMessage) (json.RawMessage, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(value)
	return json.RawMessage(canonical), err
}

func writeRemoteMCPError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

func mergeTaskRemoteMCPConfig(base, overlay json.RawMessage) (json.RawMessage, error) {
	if len(overlay) == 0 {
		return base, nil
	}
	var overlayDocument struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(overlay, &overlayDocument); err != nil {
		return nil, err
	}
	baseDocument := struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}{MCPServers: map[string]json.RawMessage{}}
	trimmed := bytes.TrimSpace(base)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &baseDocument); err != nil {
			return nil, err
		}
		if baseDocument.MCPServers == nil {
			baseDocument.MCPServers = map[string]json.RawMessage{}
		}
	}
	for name, server := range overlayDocument.MCPServers {
		baseDocument.MCPServers[name] = server
	}
	return json.Marshal(baseDocument)
}

// isTrustedPlatformMCPEndpoint reports whether endpoint points to a platform-hosted
// stateless mcp-tools service (same origin as baseURL under /mcp/, or explicitly
// listed in MULTICA_TRUSTED_MCP_ORIGINS). Task daemon/agent tokens are ONLY injected
// for trusted endpoints and are never sent to arbitrary third-party MCP hosts.
func isTrustedPlatformMCPEndpoint(endpoint *url.URL, baseURL string) bool {
	if endpoint == nil || !strings.HasPrefix(endpoint.Path, "/mcp/") {
		return false
	}
	epOrigin := strings.ToLower(endpoint.Scheme + "://" + endpoint.Host)
	if baseURL != "" {
		if base, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && base.Host != "" {
			baseOrigin := strings.ToLower(base.Scheme + "://" + base.Host)
			if epOrigin == baseOrigin {
				return true
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv("MULTICA_TRUSTED_MCP_ORIGINS")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if strings.EqualFold(strings.TrimRight(strings.TrimSpace(part), "/"), epOrigin) {
				return true
			}
		}
	}
	return false
}

func buildTrustedPlatformMCPHeaders(task Task, env map[string]string) http.Header {
	h := make(http.Header)
	if task.RemoteMCPDaemonToken != "" {
		h.Set(mcptools.HeaderTaskDaemonToken, task.RemoteMCPDaemonToken)
	}
	if tok := strings.TrimSpace(env["MULTICA_TOKEN"]); tok != "" {
		h.Set(mcptools.HeaderTaskAgentToken, tok)
	}
	if task.ID != "" {
		h.Set(mcptools.HeaderTaskID, task.ID)
	}
	if task.Attempt > 0 {
		h.Set(mcptools.HeaderTaskAttempt, strconv.Itoa(int(task.Attempt)))
	}
	if task.DispatchedAt != "" {
		h.Set(mcptools.HeaderTaskDispatched, task.DispatchedAt)
	}
	if task.WorkspaceID != "" {
		h.Set(mcptools.HeaderWorkspaceID, task.WorkspaceID)
	}
	if task.WorkspaceSlug != "" {
		h.Set(mcptools.HeaderWorkspaceSlug, task.WorkspaceSlug)
	}
	return h
}

// injectTrustedPlatformMCPHeaders augments standard-mode HTTP MCP server configs
// with task context headers ONLY when a server URL matches isTrustedPlatformMCPEndpoint.
func injectTrustedPlatformMCPHeaders(mcp json.RawMessage, baseURL string, task Task, env map[string]string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(mcp)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return mcp, nil
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil || len(doc.MCPServers) == 0 {
		return mcp, nil
	}
	trusted := buildTrustedPlatformMCPHeaders(task, env)
	if len(trusted) == 0 {
		return mcp, nil
	}
	modified := false
	for name, rawEntry := range doc.MCPServers {
		var entry map[string]any
		if json.Unmarshal(rawEntry, &entry) != nil || entry == nil {
			continue
		}
		rawURL, _ := entry["url"].(string)
		if rawURL == "" {
			continue
		}
		parsed, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil || !isTrustedPlatformMCPEndpoint(parsed, baseURL) {
			continue
		}
		headers, _ := entry["headers"].(map[string]any)
		if headers == nil {
			headers = map[string]any{}
		}
		for k, vals := range trusted {
			if len(vals) > 0 {
				headers[k] = vals[0]
			}
		}
		entry["headers"] = headers
		if updated, err := json.Marshal(entry); err == nil {
			doc.MCPServers[name] = updated
			modified = true
		}
	}
	if !modified {
		return mcp, nil
	}
	return json.Marshal(doc)
}
