package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	documentInputLimit  = 8 << 20
	documentOutputLimit = 64 << 10
	documentExpandedMax = 32 << 20
	documentPartsMax    = 512
	documentPagesMax    = 200
)

func (h *Host) readDocument(ctx context.Context, raw []byte) (string, error) {
	var args struct {
		Path string `json:"path"`
	}
	var fields map[string]jsonRaw
	if decodeToolObject(raw, &fields, &args) != nil || len(fields) != 1 || args.Path == "" || !filepath.IsLocal(args.Path) {
		return "", errors.New("document reader requires one relative file path")
	}
	file, err := openForRead(h.root, args.Path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("document reader requires a regular file")
	}
	if info.Size() > documentInputLimit {
		return "", errors.New("document exceeds the 8 MiB input limit")
	}
	data, err := io.ReadAll(io.LimitReader(file, documentInputLimit+1))
	if err != nil || len(data) > documentInputLimit {
		return "", errors.New("document could not be read within the input limit")
	}
	return ExtractDocumentText(ctx, args.Path, data)
}

// ExtractDocumentText applies the same bounded parser registry to authorized
// attachment bytes and confined workspace files.
func ExtractDocumentText(ctx context.Context, filename string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > documentInputLimit {
		return "", errors.New("document input must be between 1 byte and 8 MiB")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	parser, ok := documentParsers[strings.ToLower(filepath.Ext(filename))]
	if !ok {
		return "", errors.New("unsupported document format; supported formats are PDF, DOCX, PPTX, and XLSX")
	}
	text, err := parser(ctx, data)
	if err != nil {
		return "", err
	}
	if len(text) > documentOutputLimit {
		text = truncateDocumentText(text)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return strings.ToValidUTF8(text, "�"), nil
}

type documentParser func(context.Context, []byte) (string, error)

var documentParsers = map[string]documentParser{
	".pdf":  extractPDFText,
	".docx": func(_ context.Context, data []byte) (string, error) { return extractWordText(data) },
	".pptx": func(_ context.Context, data []byte) (string, error) { return extractPresentationText(data) },
	".xlsx": func(_ context.Context, data []byte) (string, error) { return extractSpreadsheetText(data) },
}

func truncateDocumentText(text string) string {
	marker := "\n[document text truncated at 64 KiB]"
	limit := documentOutputLimit - len(marker)
	for limit > 0 && !utf8.ValidString(text[:limit]) {
		limit--
	}
	return text[:limit] + marker
}

type jsonRaw = json.RawMessage

func decodeToolObject(raw []byte, fields *map[string]json.RawMessage, out any) error {
	if json.Unmarshal(raw, fields) != nil || *fields == nil {
		return errors.New("invalid tool arguments")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil {
		return errors.New("invalid tool arguments")
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("invalid tool arguments")
	}
	return nil
}

func extractPDFText(ctx context.Context, data []byte) (string, error) {
	program, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", errors.New("PDF text extraction is unavailable: install pdftotext on the execution host; OCR is not supported")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "-f", "1", "-l", strconv.Itoa(documentPagesMax), "-enc", "UTF-8", "-layout", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Env = []string{"LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	output := &boundedWriter{limit: documentOutputLimit}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("PDF extraction exceeded the 10 second time limit")
		}
		if errors.Is(output.err, errOutputLimit) {
			return "", errors.New("PDF text exceeds the 64 KiB extraction limit")
		}
		return "", errors.New("PDF is malformed, encrypted, or could not be extracted")
	}
	text := output.String()
	if strings.Count(text, "\f") >= documentPagesMax {
		text += "\n[PDF extraction stopped after 200 pages]"
	}
	return text, nil
}

func PDFTextExtractionAvailable() bool {
	_, err := exec.LookPath("pdftotext")
	return err == nil
}

var errOutputLimit = errors.New("document output limit exceeded")

type boundedWriter struct {
	bytes.Buffer
	limit int
	err   error
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if w.Len()+len(p) > w.limit {
		w.err = errOutputLimit
		remaining := max(0, w.limit-w.Len())
		if remaining > 0 {
			_, _ = w.Buffer.Write(p[:remaining])
		}
		return remaining, errOutputLimit
	}
	return w.Buffer.Write(p)
}

func openDocumentZip(data []byte) (*zip.Reader, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) == 0 || len(reader.File) > documentPartsMax {
		return nil, errors.New("Office document package is invalid or has too many parts")
	}
	var total uint64
	for _, file := range reader.File {
		total += file.UncompressedSize64
		if file.UncompressedSize64 > documentExpandedMax || total > documentExpandedMax {
			return nil, errors.New("Office document expanded size exceeds 32 MiB")
		}
	}
	return reader, nil
}

func zipText(reader *zip.Reader, name string) ([]byte, error) {
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		input, err := file.Open()
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(input, documentExpandedMax+1))
		closeErr := input.Close()
		if err := errors.Join(readErr, closeErr); err != nil || len(data) > documentExpandedMax {
			return nil, errors.New("Office document part could not be read within its limit")
		}
		return data, nil
	}
	return nil, fmt.Errorf("Office document part %q is missing", name)
}

func xmlText(data []byte) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var out strings.Builder
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return out.String(), nil
		}
		if err != nil {
			return "", errors.New("Office document XML is malformed")
		}
		if text, ok := token.(xml.CharData); ok {
			value := strings.TrimSpace(string(text))
			if value != "" {
				if out.Len()+len(value)+1 > documentOutputLimit {
					return out.String() + "\n[document text truncated at 64 KiB]", nil
				}
				out.WriteString(value)
				out.WriteByte('\n')
			}
		}
	}
}

func extractWordText(data []byte) (string, error) {
	reader, err := openDocumentZip(data)
	if err != nil {
		return "", err
	}
	content, err := zipText(reader, "word/document.xml")
	if err != nil {
		return "", err
	}
	return xmlText(content)
}

func extractPresentationText(data []byte) (string, error) {
	reader, err := openDocumentZip(data)
	if err != nil {
		return "", err
	}
	var slides []*zip.File
	for _, file := range reader.File {
		if strings.HasPrefix(file.Name, "ppt/slides/slide") && strings.HasSuffix(file.Name, ".xml") {
			slides = append(slides, file)
		}
	}
	sort.Slice(slides, func(i, j int) bool {
		return officePartNumber(slides[i].Name) < officePartNumber(slides[j].Name)
	})
	if len(slides) == 0 {
		return "", errors.New("presentation has no slides")
	}
	var out strings.Builder
	for i, slide := range slides[:min(len(slides), documentPagesMax)] {
		content, err := readZipPart(slide)
		if err != nil {
			return "", err
		}
		text, err := xmlText(content)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "Slide %d\n%s\n", i+1, text)
		if out.Len() >= documentOutputLimit {
			out.WriteString("\n[document text truncated at 64 KiB]")
			break
		}
	}
	if len(slides) > documentPagesMax {
		out.WriteString("\n[extraction stopped after 200 slides]")
	}
	return out.String(), nil
}

func extractSpreadsheetText(data []byte) (string, error) {
	reader, err := openDocumentZip(data)
	if err != nil {
		return "", err
	}
	var shared []string
	if stringsFileExists(reader, "xl/sharedStrings.xml") {
		content, err := zipText(reader, "xl/sharedStrings.xml")
		if err != nil {
			return "", err
		}
		shared, err = spreadsheetSharedStrings(content)
		if err != nil {
			return "", err
		}
	}
	var sheets []*zip.File
	for _, file := range reader.File {
		if strings.HasPrefix(file.Name, "xl/worksheets/sheet") && strings.HasSuffix(file.Name, ".xml") {
			sheets = append(sheets, file)
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return officePartNumber(sheets[i].Name) < officePartNumber(sheets[j].Name) })
	if len(sheets) == 0 {
		return "", errors.New("spreadsheet has no worksheets")
	}
	var out strings.Builder
	for sheetIndex, sheet := range sheets[:min(len(sheets), documentPagesMax)] {
		content, err := readZipPart(sheet)
		if err != nil {
			return "", err
		}
		rows, err := spreadsheetRows(content, shared)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "Sheet %d\n", sheetIndex+1)
		for _, row := range rows {
			out.WriteString(strings.Join(row, "\t"))
			out.WriteByte('\n')
			if out.Len() >= documentOutputLimit {
				out.WriteString("\n[document text truncated at 64 KiB]")
				break
			}
		}
		if out.Len() >= documentOutputLimit {
			out.WriteString("\n[document text truncated at 64 KiB]")
			break
		}
	}
	if len(sheets) > documentPagesMax {
		out.WriteString("\n[extraction stopped after 200 worksheets]")
	}
	return out.String(), nil
}

func stringsFileExists(reader *zip.Reader, name string) bool {
	for _, file := range reader.File {
		if file.Name == name {
			return true
		}
	}
	return false
}

func readZipPart(file *zip.File) ([]byte, error) {
	input, err := file.Open()
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(input, documentExpandedMax+1))
	closeErr := input.Close()
	if err := errors.Join(readErr, closeErr); err != nil || len(data) > documentExpandedMax {
		return nil, errors.New("Office document part could not be read within its limit")
	}
	return data, nil
}

func officePartNumber(name string) int {
	base := filepath.Base(name)
	start := strings.IndexFunc(base, func(r rune) bool { return r >= '0' && r <= '9' })
	if start < 0 {
		return 0
	}
	end := start
	for end < len(base) && base[end] >= '0' && base[end] <= '9' {
		end++
	}
	value, _ := strconv.Atoi(base[start:end])
	return value
}

func spreadsheetSharedStrings(data []byte) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var values []string
	var current strings.Builder
	inShared := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return values, nil
		}
		if err != nil {
			return nil, errors.New("spreadsheet shared strings are malformed")
		}
		switch token := token.(type) {
		case xml.StartElement:
			if token.Name.Local == "si" {
				inShared = true
				current.Reset()
			}
		case xml.CharData:
			if inShared {
				current.Write(token)
			}
		case xml.EndElement:
			if token.Name.Local == "si" && inShared {
				values = append(values, current.String())
				inShared = false
			}
		}
		if len(values) > 1_000_000 {
			return nil, errors.New("spreadsheet has too many shared strings")
		}
	}
}

func spreadsheetRows(data []byte, shared []string) ([][]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var rows [][]string
	var row []string
	var cellValue strings.Builder
	cellType := ""
	inCell := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, errors.New("spreadsheet worksheet XML is malformed")
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "row":
				row = nil
			case "c":
				inCell = true
				cellType = ""
				cellValue.Reset()
				for _, attr := range token.Attr {
					if attr.Name.Local == "t" {
						cellType = attr.Value
					}
				}
			}
		case xml.CharData:
			if inCell {
				cellValue.Write(token)
			}
		case xml.EndElement:
			switch token.Name.Local {
			case "v", "t":
			case "c":
				value := cellValue.String()
				if cellType == "s" {
					index, err := strconv.Atoi(value)
					if err != nil || index < 0 || index >= len(shared) {
						return nil, errors.New("spreadsheet shared string index is invalid")
					}
					value = shared[index]
				}
				row = append(row, value)
				inCell = false
			case "row":
				rows = append(rows, row)
				if len(rows) > 100_000 {
					return nil, errors.New("worksheet has too many rows")
				}
			}
		}
	}
}
