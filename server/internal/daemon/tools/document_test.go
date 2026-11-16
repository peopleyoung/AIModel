package tools

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestReadDocumentExtractsOfficeText(t *testing.T) {
	for _, test := range []struct {
		name  string
		parts map[string]string
		want  []string
	}{
		{name: "docx", parts: map[string]string{"word/document.xml": `<document><body><p><t>Quarterly plan</t></p><p><t>Next steps</t></p></body></document>`}, want: []string{"Quarterly plan", "Next steps"}},
		{name: "pptx", parts: map[string]string{"ppt/slides/slide2.xml": `<s><t>Second slide</t></s>`, "ppt/slides/slide1.xml": `<s><t>First slide</t></s>`}, want: []string{"Slide 1", "First slide", "Slide 2", "Second slide"}},
		{name: "xlsx", parts: map[string]string{"xl/sharedStrings.xml": `<sst><si><t>Item</t></si><si><t>Ready</t></si></sst>`, "xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row></sheetData></worksheet>`}, want: []string{"Sheet 1", "Item\tReady"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := makeOfficePackage(t, test.parts)
			path := strings.TrimSuffix(test.name, "x")
			if test.name == "xlsx" {
				path = "input.xlsx"
			} else {
				path = "input." + test.name
			}
			host := documentTestHost(t, path, data)
			output, err := host.Execute(context.Background(), llm.ToolCall{Name: "read_document", Arguments: documentTestJSON(t, map[string]string{"path": path})})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range test.want {
				if !strings.Contains(output, want) {
					t.Errorf("document output %q does not contain %q", output, want)
				}
			}
		})
	}
}

func TestExtractDocumentTextForAuthorizedAttachment(t *testing.T) {
	data := makeOfficePackage(t, map[string]string{"word/document.xml": `<document><body><p><t>Authorized attachment text</t></p></body></document>`})
	got, err := ExtractDocumentText(context.Background(), "brief.docx", data)
	if err != nil || !strings.Contains(got, "Authorized attachment text") {
		t.Fatalf("extracted text=%q error=%v", got, err)
	}
	if _, err := ExtractDocumentText(context.Background(), "brief.docx", []byte("not a zip")); err == nil || !strings.Contains(err.Error(), "package is invalid") {
		t.Fatalf("malformed DOCX error=%v", err)
	}
}

func TestReadDocumentRejectsUnknownOrMalformedInputs(t *testing.T) {
	for _, test := range []struct {
		name string
		path string
		data []byte
		args string
		want string
	}{
		{name: "unsupported extension", path: "input.odt", data: []byte("data"), args: `{"path":"input.odt"}`, want: "unsupported document format"},
		{name: "bad office zip", path: "input.docx", data: []byte("not a zip"), args: `{"path":"input.docx"}`, want: "package is invalid"},
		{name: "unknown argument", path: "input.docx", data: []byte("data"), args: `{"path":"input.docx","url":"https://example.com"}`, want: "document reader requires"},
		{name: "trailing JSON value", path: "input.docx", data: []byte("data"), args: `{"path":"input.docx"}{}`, want: "document reader requires"},
	} {
		t.Run(test.name, func(t *testing.T) {
			host := documentTestHost(t, test.path, test.data)
			_, err := host.Execute(context.Background(), llm.ToolCall{Name: "read_document", Arguments: json.RawMessage(test.args)})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error=%v, want %q", err, test.want)
			}
		})
	}
}

func TestTruncateDocumentTextPreservesUTF8AndSignalsLoss(t *testing.T) {
	input := strings.Repeat("文", documentOutputLimit)
	got := truncateDocumentText(input)
	if len(got) > documentOutputLimit || !utf8.ValidString(got) || !strings.HasSuffix(got, "[document text truncated at 64 KiB]") {
		t.Fatalf("truncated text length=%d valid=%v suffix=%q", len(got), utf8.ValidString(got), got[max(0, len(got)-40):])
	}
}

func makeOfficePackage(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "package.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range parts {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func documentTestHost(t *testing.T, name string, data []byte) *Host {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	host, err := New(dir, Permissions{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	return host
}

func documentTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
