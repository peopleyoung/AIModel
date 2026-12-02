package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
)

func harnessBehaviorTools() []map[string]any {
	return []map[string]any{
		{"name": "multica_execute_behavior", "description": "Execute an explicitly mapped behavior for this fixed role and active claim. Supported mappings include catalog search, preannotation delivery proposals, submission of human-approved training plans, and recorded deployment status. A proposal requires human delivery and never writes to the annotation platform. Keep operation_id stable on retry; after a timeout query multica_get_behavior_operation before deciding whether to retry. Role view lists mappings, input conversion and gaps.", "inputSchema": json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string","format":"uuid"},"behavior_id":{"type":"string"},"connector_version":{"type":"string"},"parameters":{"type":"object","additionalProperties":true},"write_intent":{"type":"object","properties":{"action":{"type":"string"},"subject_id":{"type":"string"},"expected_state":{"type":"string"},"expected_revision":{"type":"integer","minimum":0},"target_state":{"type":"string"},"review_id":{"type":"string"}},"required":["action","subject_id","expected_state","expected_revision","target_state","review_id"],"additionalProperties":false}},"required":["operation_id","behavior_id","connector_version","parameters"],"additionalProperties":false}`)},
		{"name": "multica_get_behavior_operation", "description": "Look up the persisted result of an exact operation in the current claim. A timeout is an unknown outcome, not success. A missing operation permits retry only with the same operation_id and exact parameters.", "inputSchema": json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string","format":"uuid"}},"required":["operation_id"],"additionalProperties":false}`)},
	}
}
func harnessBehaviorRequest(ctx context.Context, run *Client, base string, task Task, env map[string]string, name string, raw []byte) ([]byte, error) {
	if task.Ontology == nil || task.Preannotation != nil || !strings.HasPrefix(env["MULTICA_TOKEN"], "mat_") {
		return nil, errors.New("behavior tool unavailable")
	}
	var args map[string]json.RawMessage
	if len(raw) > 32768 || json.Unmarshal(raw, &args) != nil || args == nil {
		return nil, errors.New("invalid behavior arguments")
	}
	allowed := map[string]bool{"operation_id": true}
	method := http.MethodGet
	if name == "multica_execute_behavior" {
		method = http.MethodPost
		for _, key := range []string{"behavior_id", "connector_version", "parameters", "write_intent"} {
			allowed[key] = true
		}
	} else if name != "multica_get_behavior_operation" {
		return nil, errors.New("unknown behavior tool")
	}
	for key := range args {
		if !allowed[key] {
			return nil, errors.New("unsupported behavior argument")
		}
	}
	var operation string
	if json.Unmarshal(args["operation_id"], &operation) != nil {
		return nil, errors.New("operation_id is required")
	}
	if _, err := util.ParseUUID(operation); err != nil {
		return nil, errors.New("invalid operation_id")
	}
	if method == http.MethodPost {
		var b, c string
		var p map[string]json.RawMessage
		if json.Unmarshal(args["behavior_id"], &b) != nil || b == "" || json.Unmarshal(args["connector_version"], &c) != nil || c == "" || json.Unmarshal(args["parameters"], &p) != nil || p == nil {
			return nil, errors.New("invalid behavior request")
		}
	}
	path := "/api/workspaces/" + url.PathEscape(task.WorkspaceID) + "/ontology/behavior-operations"
	var body io.Reader
	if method == http.MethodGet {
		path += "/" + url.PathEscape(operation)
	} else {
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+env["MULTICA_TOKEN"])
	req.Header.Set("X-Workspace-ID", task.WorkspaceID)
	req.Header.Set("Content-Type", "application/json")
	response, err := run.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	output, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(output) > 1<<20 {
		return nil, errors.New("behavior response exceeds limit")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &harnessBusinessHTTPError{statusCode: response.StatusCode}
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(output, &result) != nil || result == nil {
		return nil, errors.New("invalid behavior response")
	}
	return output, nil
}
