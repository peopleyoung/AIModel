package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/nuwa"
	"gopkg.in/yaml.v3"
)

// This is the existing official SDK's model loop and MCP transport, with the
// actual pinned Python engine. Only the external semantic model is synthetic.
func TestHarnessDistributionNuwaSyntheticOntology(t *testing.T) {
	harnessRoot, nuwaRoot := os.Getenv("MULTICA_TEST_HARNESS_DIR"), os.Getenv("MULTICA_TEST_NUWA_DIR")
	if harnessRoot == "" || nuwaRoot == "" {
		t.Skip("explicit managed Harness and Nuwa distributions required")
	}
	distribution, err := harness.DistributionAt(harnessRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_NUWA_DIR", nuwaRoot)
	t.Setenv("PROVIDER_API_KEY", "provider-secret-canary")
	answer, err := os.ReadFile(filepath.Join("..", "..", "..", "packages", "nuwa-runtime", "test", "fixtures", "answer.json"))
	if err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "task-nuwa-probe", WorkspaceID: assetTestWS}
	cwd := t.TempDir()
	mcp, set, err := startTaskHarnessPlatform(context.Background(), task, NewClient("http://127.0.0.1"), "http://127.0.0.1", map[string]string{"MULTICA_TOKEN": "business-secret-canary"}, cwd, harness.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	var steps atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Error("wrong official model protocol")
			w.WriteHeader(400)
			return
		}
		var body struct {
			Input json.RawMessage
			Tools []struct {
				Name       string
				Parameters json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid model request")
			w.WriteHeader(400)
			return
		}
		for _, secret := range []string{"provider-secret-canary", "business-secret-canary", nuwaRoot} {
			if strings.Contains(string(body.Input), secret) {
				t.Error("private configuration entered model input")
			}
		}
		found := false
		for _, tool := range body.Tools {
			if tool.Name == "mcp__multica__"+nuwa.ToolName {
				found = true
				if strings.Contains(string(tool.Parameters), "workspace_id") || strings.Contains(string(tool.Parameters), "command") {
					t.Error("probe accepts agent-selected execution inputs")
				}
			}
			if strings.Contains(tool.Name, "shell") || strings.Contains(tool.Name, "install_plugin") || strings.Contains(tool.Name, "subagent") {
				t.Error("disabled execution tool exposed")
			}
		}
		if !found {
			t.Error("managed probe missing from official tool catalog")
		}
		step := steps.Add(1)
		args := map[string]any{"action": "start", "synthetic": true}
		var item map[string]any
		switch step {
		case 1:
		case 2:
			report := probeReportFromHistory(body.Input)
			if report == nil || report["status"] != "waiting_for_answer" {
				t.Errorf("engine card missing: %.300s", body.Input)
				w.WriteHeader(400)
				return
			}
			cards, _ := report["tasks"].([]any)
			if len(cards) != 1 {
				t.Error("expected one semantic card")
				w.WriteHeader(400)
				return
			}
			card := cards[0].(map[string]any)
			if !strings.Contains(card["prompt"].(string), "维修工单") || card["expect"] == nil {
				t.Error("source or answer contract missing")
			}
			args = map[string]any{"action": "answer", "card_id": card["task_id"], "answer": json.RawMessage(answer), "reason": "Deterministic semantic answer to the fixed synthetic repair procedure."}
		case 3:
			report := probeReportFromHistory(body.Input)
			if report == nil || report["status"] != "answered" {
				t.Error("host answer was not accepted")
				w.WriteHeader(400)
				return
			}
			args = map[string]any{"action": "build"}
		case 4:
			report := probeReportFromHistory(body.Input)
			assertNuwaCandidate(t, report)
			item = map[string]any{"type": "message", "id": "msg_nuwa", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "synthetic ontology candidate ready; production disabled", "annotations": []any{}}}}
		default:
			t.Error("unexpected second loop or model retry")
			w.WriteHeader(400)
			return
		}
		if item == nil {
			raw, _ := json.Marshal(args)
			item = map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", step), "call_id": fmt.Sprintf("call_%d", step), "name": "mcp__multica__" + nuwa.ToolName, "arguments": string(raw), "status": "completed"}
		}
		id := fmt.Sprintf("resp_nuwa_%d", step)
		response := map[string]any{"id": id, "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2, "total_tokens": 12, "input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0}}}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": id, "status": "in_progress"}},
			{"type": "response.output_item.added", "output_index": 0, "item": item},
			{"type": "response.output_item.done", "output_index": 0, "item": item},
			{"type": "response.completed", "response": response},
		} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer model.Close()
	options := agent.HarnessOptions{Distribution: distribution, Profile: harness.Profile{Home: t.TempDir(), Gateway: model.URL + "/v1", Model: "fake-gpt", API: "responses", ContextTokens: 1000000, MaxOutputTokens: 4096, MCP: mcp}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake-model-token"}}
	session, err := agent.NewHarness(options).Execute(context.Background(), buildHarnessPrompt(task), agent.ExecOptions{Cwd: cwd, Timeout: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "synthetic ontology candidate ready; production disabled" || !session.TerminalObserved() || steps.Load() != 4 {
		t.Fatalf("official runtime outcome %+v; model steps=%d", result, steps.Load())
	}
}

func probeReportFromHistory(raw json.RawMessage) map[string]any {
	var items []struct {
		Type   string
		Output any
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var find func(any) map[string]any
	find = func(value any) map[string]any {
		switch v := value.(type) {
		case string:
			var decoded any
			if json.Unmarshal([]byte(v), &decoded) == nil {
				return find(decoded)
			}
		case map[string]any:
			if v["validation_scope"] == "synthetic_text_probe" {
				return v
			}
			for _, child := range v {
				if found := find(child); found != nil {
					return found
				}
			}
		case []any:
			for _, child := range v {
				if found := find(child); found != nil {
					return found
				}
			}
		}
		return nil
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Type == "function_call_output" {
			return find(items[i].Output)
		}
	}
	return nil
}

func assertNuwaCandidate(t *testing.T, report map[string]any) {
	t.Helper()
	if report == nil || report["status"] != "candidate_ready" {
		t.Errorf("no candidate: %v", report)
		return
	}
	if report["production_enabled"] != false || report["human_approval"] != false || report["host_harness_version"] != harness.Version {
		t.Error("false production/approval/compatibility claim")
	}
	provenance := report["provenance"].(map[string]any)
	if provenance["nuwa_version"] != "0.9.8.4" || provenance["source_sha256"] != "906576f1d803958c5242b4a36a2a10c0ad9e7cd73b839b638ec5e53b5f66e019" || len(provenance["dependencies_sha256"].(string)) != 64 {
		t.Error("missing pinned provenance")
	}
	embedding := report["embedding"].(map[string]any)
	if embedding["used"] != false || embedding["status"] != "not_configured" {
		t.Error("synthetic probe claimed embedding validation")
	}
	for _, enabled := range report["capabilities"].(map[string]any) {
		if enabled != false {
			t.Error("declarative models claimed executable capability")
		}
	}
	want := map[string]string{"m1-object-model.yaml": "aggregates", "m2-behavior-model.yaml": "behaviors", "m3-rule-model.yaml": "rules", "me-event-model.yaml": "events", "m4-scene-model.yaml": "use_cases", "m6-flow-model.yaml": "flows", "io-model.yaml": "tables", "cases.yaml": "cases", "manifest.json": ""}
	names := map[string]string{"m1-object-model.yaml": "RepairOrder", "m2-behavior-model.yaml": "assign_owner", "m3-rule-model.yaml": "OwnerRequired", "me-event-model.yaml": "OwnerAssigned", "m4-scene-model.yaml": "AssignRepair", "m6-flow-model.yaml": "RepairAssignment", "io-model.yaml": "repair_order", "cases.yaml": "AssignRepairSuccess"}
	artifacts, _ := report["artifacts"].([]any)
	if len(artifacts) != 9 {
		t.Errorf("got %d artifacts", len(artifacts))
		return
	}
	for _, artifact := range artifacts {
		file := artifact.(map[string]any)
		name := file["name"].(string)
		content := file["content"].(string)
		section, ok := want[name]
		if !ok {
			t.Errorf("unexpected/duplicate file %q", name)
			continue
		}
		delete(want, name)
		hash := sha256.Sum256([]byte(content))
		if file["sha256"] != hex.EncodeToString(hash[:]) || file["bytes"] != float64(len(content)) {
			t.Errorf("invalid artifact evidence %s", name)
		}
		if section != "" {
			var doc map[string]any
			if yaml.Unmarshal([]byte(content), &doc) != nil {
				t.Errorf("invalid YAML %s", name)
				continue
			}
			rows, _ := doc[section].([]any)
			if len(rows) == 0 {
				t.Errorf("empty model face %s", name)
				continue
			}
			row := rows[0].(map[string]any)
			if row["name"] != names[name] {
				t.Errorf("wrong synthetic element in %s", name)
			}
			switch name {
			case "m2-behavior-model.yaml", "m3-rule-model.yaml":
				if row["object"] != "RepairOrder" {
					t.Error("object reference was not transcribed")
				}
			case "me-event-model.yaml":
				if row["producer"] != "assign_owner" {
					t.Error("event producer was not transcribed")
				}
			case "m4-scene-model.yaml":
				steps := row["steps"].([]any)
				if len(steps) != 3 || steps[0].(map[string]any)["ref"] != "OwnerRequired" || steps[1].(map[string]any)["ref"] != "assign_owner" || steps[2].(map[string]any)["ref"] != "OwnerAssigned" {
					t.Error("scene references do not match the supplied procedure")
				}
			case "m6-flow-model.yaml":
				activities := row["activities"].([]any)
				if len(activities) != 3 || activities[1].(map[string]any)["use_case"] != "AssignRepair" {
					t.Error("flow scene reference missing")
				}
			}
		} else if !strings.Contains(content, `"human_approval": false`) {
			t.Error("manifest omitted synthetic approval boundary")
		}
	}
	if len(want) != 0 {
		t.Errorf("missing files %v", want)
	}
	if report["evidence"].(map[string]any)["open_engine_tasks"] != float64(0) {
		t.Error("candidate has unanswered engine cards")
	}
}
