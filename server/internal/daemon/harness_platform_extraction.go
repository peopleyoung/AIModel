package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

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
		case "action", "extraction_id", "material_id", "offset":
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
	case "get", "wait", "source", "claim", "answer", "propose", "build", "cancel", "resume":
		if json.Unmarshal(input["extraction_id"], &id) != nil {
			return nil, errors.New("extraction identity required")
		}
		parsed, err := util.ParseUUID(id)
		if err != nil {
			return nil, errors.New("invalid extraction identity")
		}
		path += "/" + util.UUIDToString(parsed)
		switch action {
		case "get", "wait":
			method = http.MethodGet
		case "source":
			if id != task.OntologyExtractionID {
				return nil, errors.New("source requires this conversation's extraction")
			}
			var materialID string
			if json.Unmarshal(input["material_id"], &materialID) != nil {
				return nil, errors.New("source material identity required")
			}
			material, err := util.ParseUUID(materialID)
			if err != nil {
				return nil, errors.New("invalid source material identity")
			}
			var offset int
			if raw, exists := input["offset"]; exists && (json.Unmarshal(raw, &offset) != nil || offset < 0) {
				return nil, errors.New("invalid source offset")
			}
			query := url.Values{"material_id": {util.UUIDToString(material)}, "offset": {strconv.Itoa(offset)}}
			path += "/source?" + query.Encode()
			method = http.MethodGet
		default:
			path += "/" + action
		}
	default:
		return nil, errors.New("unsupported extraction action")
	}
	encoded, err := json.Marshal(map[string]any{"method": method, "path": path, "body": body})
	if err != nil {
		return nil, err
	}
	if action == "wait" {
		if id != task.OntologyExtractionID {
			return nil, errors.New("wait requires this conversation's extraction")
		}
		return waitForOntologyExtraction(ctx, run, base, task, env, encoded)
	}
	return harnessBusinessRequest(ctx, run, base, task, env, encoded)
}

// Each read uses the task credential, so revocation also stops a wait.
func waitForOntologyExtraction(ctx context.Context, run *Client, base string, task Task, env map[string]string, request []byte) ([]byte, error) {
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		body, err := harnessBusinessRequest(ctx, run, base, task, env, request)
		if err != nil {
			return nil, err
		}
		var status struct {
			State string `json:"state"`
		}
		if json.Unmarshal(body, &status) != nil {
			return nil, errors.New("invalid extraction response")
		}
		if status.State != "queued" && status.State != "running" {
			return body, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return body, nil
		case <-tick.C:
		}
	}
}
