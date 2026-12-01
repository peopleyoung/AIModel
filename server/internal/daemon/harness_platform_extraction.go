package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/multica-ai/multica/server/internal/util"
)

func harnessOntologyExtractionRequest(ctx context.Context, run *Client, base string, task Task, env map[string]string, raw []byte) ([]byte, error) {
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return nil, errors.New("invalid extraction arguments")
	}
	body := map[string]json.RawMessage{}
	for key, value := range input {
		switch key {
		case "action", "extraction_id":
		case "client_token", "sources", "card_id", "revision", "input_digest", "answer", "reason", "evidence":
			body[key] = value
		default:
			return nil, errors.New("unsupported extraction argument")
		}
	}
	var action, id string
	if json.Unmarshal(input["action"], &action) != nil {
		return nil, errors.New("invalid extraction action")
	}
	path := "/api/workspaces/" + url.PathEscape(task.WorkspaceID) + "/ontology/extractions"
	method := http.MethodPost
	switch action {
	case "submit":
		if _, exists := input["extraction_id"]; exists {
			return nil, errors.New("submit cannot target an existing extraction")
		}
	case "get", "claim", "answer", "build", "cancel", "resume":
		if json.Unmarshal(input["extraction_id"], &id) != nil {
			return nil, errors.New("extraction identity required")
		}
		parsed, err := util.ParseUUID(id)
		if err != nil {
			return nil, errors.New("invalid extraction identity")
		}
		path += "/" + util.UUIDToString(parsed)
		if action == "get" {
			method = http.MethodGet
		} else {
			path += "/" + action
		}
	default:
		return nil, errors.New("unsupported extraction action")
	}
	encoded, err := json.Marshal(map[string]any{"method": method, "path": path, "body": body})
	if err != nil {
		return nil, err
	}
	return harnessBusinessRequest(ctx, run, base, task, env, encoded)
}
