package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestReadStructuredPagesCSVJSONAndJSONL(t *testing.T) {
	for _, test := range []struct {
		name   string
		format string
		data   string
		first  string
		second string
	}{
		{name: "csv", format: "csv", data: "id,name\n1,Ada\n2,Lin\n3,Sam\n", first: `"columns":["id","name"]`, second: `"records":[["3","Sam"]]`},
		{name: "json array", format: "json", data: `[{"id":1},{"id":2},{"id":3}]`, first: `"records":[{"id":1},{"id":2}]`, second: `"records":[{"id":3}]`},
		{name: "jsonl", format: "jsonl", data: "{\"id\":1}\n{\"id\":2}\n{\"id\":3}\n", first: `"records":[{"id":1},{"id":2}]`, second: `"records":[{"id":3}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			host, path := structuredTestHost(t, test.data)
			first := structuredCall(t, host, path, test.format, 0, 2)
			if !strings.Contains(first, test.first) || !strings.Contains(first, `"next_offset":2`) || !strings.Contains(first, `"has_more":true`) {
				t.Fatalf("unexpected first page: %s", first)
			}
			second := structuredCall(t, host, path, test.format, 2, 2)
			if !strings.Contains(second, test.second) || !strings.Contains(second, `"next_offset":3`) || !strings.Contains(second, `"has_more":false`) {
				t.Fatalf("unexpected second page: %s", second)
			}
		})
	}
}

func TestReadStructuredRejectsMalformedAndOverBudgetData(t *testing.T) {
	for _, test := range []struct {
		name   string
		format string
		data   string
		limit  int
		offset int
		want   string
	}{
		{name: "csv width mismatch", format: "csv", data: "a,b\n1\n", limit: 10, want: "expected 2"},
		{name: "invalid jsonl", format: "jsonl", data: "not-json\n", limit: 10, want: "invalid JSONL"},
		{name: "invalid json", format: "json", data: `{"id":1}`, limit: 10, want: "top-level array"},
		{name: "page output limit", format: "jsonl", data: strings.Repeat(`"`+strings.Repeat("x", 30000)+`"`+"\n", 3), limit: 3, want: "64 KiB page output limit"},
		{name: "CSV cursor past end", format: "csv", data: "a\n1\n", offset: 2, limit: 1, want: "offset exceeds CSV record count"},
	} {
		t.Run(test.name, func(t *testing.T) {
			host, path := structuredTestHost(t, test.data)
			_, err := host.readStructured(context.Background(), mustJSON(t, map[string]any{"path": path, "format": test.format, "offset": test.offset, "limit": test.limit}))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error=%v, want %q", err, test.want)
			}
		})
	}
}

func TestReadStructuredChecksCancellationAndExposesSameRemoteContract(t *testing.T) {
	if !hasTool(environmentDefinitions(Permissions{}, false), "read_structured") {
		t.Fatal("read_structured is missing from the shared environment definition")
	}
	host, path := structuredTestHost(t, `[{"ok":true}]`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := host.Execute(ctx, llm.ToolCall{Name: "read_structured", Arguments: mustJSON(t, map[string]any{"path": path, "format": "json"})})
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("cancelled read error=%v", err)
	}
}

func structuredTestHost(t *testing.T, contents string) (*Host, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "input.data"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := New(dir, Permissions{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	return host, "input.data"
}

func structuredCall(t *testing.T, host *Host, path, format string, offset, limit int) string {
	t.Helper()
	result, err := host.Execute(context.Background(), llm.ToolCall{Name: "read_structured", Arguments: mustJSON(t, map[string]any{"path": path, "format": format, "offset": offset, "limit": limit})})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if json.Unmarshal([]byte(result), &decoded) != nil {
		t.Fatalf("invalid structured output: %s", result)
	}
	return result
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
