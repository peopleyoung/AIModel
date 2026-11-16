package tools

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

const (
	structuredScanLimit = 8 << 20
	structuredPageLimit = 64 << 10
	structuredRowLimit  = 32 << 10
	structuredRowsLimit = 200
)

type structuredArgs struct {
	Path   string `json:"path"`
	Format string `json:"format"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (h *Host) readStructured(ctx context.Context, raw json.RawMessage) (string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return "", errors.New("structured data arguments must be an object")
	}
	for key, value := range fields {
		if key != "path" && key != "format" && key != "offset" && key != "limit" || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return "", errors.New("unknown or null structured data argument")
		}
	}
	args := structuredArgs{Limit: 50}
	if json.Unmarshal(raw, &args) != nil || args.Path == "" || !filepath.IsLocal(args.Path) {
		return "", errors.New("structured data path must be relative to the work directory")
	}
	if args.Format != "csv" && args.Format != "json" && args.Format != "jsonl" {
		return "", errors.New("unsupported structured data format; use csv, json, or jsonl")
	}
	if args.Offset < 0 || args.Limit < 1 || args.Limit > structuredRowsLimit {
		return "", errors.New("record offset must be nonnegative and limit must be between 1 and 200")
	}
	f, err := openForRead(h.root, args.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("structured data tool requires a regular file")
	}
	if info.Size() == 0 {
		return "", errors.New("structured data file is empty")
	}
	data, err := io.ReadAll(io.LimitReader(f, structuredScanLimit+1))
	if err != nil {
		return "", err
	}
	truncated := len(data) > structuredScanLimit || info.Size() > int64(len(data))
	if len(data) > structuredScanLimit {
		data = data[:structuredScanLimit]
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var columns []string
	var records []json.RawMessage
	var more bool
	switch args.Format {
	case "csv":
		columns, records, more, err = readCSVRecords(data, args, truncated)
	case "jsonl":
		records, more, err = readJSONLRecords(data, args, truncated)
	case "json":
		records, more, err = readJSONArrayRecords(data, args, truncated)
	}
	if err != nil {
		return "", err
	}
	result := map[string]any{
		"path": args.Path, "format": args.Format, "offset": args.Offset,
		"next_offset": args.Offset + len(records), "records": records,
		"has_more": more, "scan_limit_bytes": structuredScanLimit,
	}
	if columns != nil {
		result["columns"] = columns
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return "", err
	}
	if len(encoded) > structuredPageLimit {
		return "", errors.New("structured records exceed the 64 KiB page output limit; reduce limit or process the source file first")
	}
	return string(encoded), nil
}

func readCSVRecords(data []byte, args structuredArgs, truncated bool) ([]string, []json.RawMessage, bool, error) {
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	columns, err := reader.Read()
	if err != nil {
		return nil, nil, false, fmt.Errorf("invalid CSV header: %w", err)
	}
	if len(columns) == 0 || len(columns) > 4096 {
		return nil, nil, false, errors.New("CSV column count must be between 1 and 4096")
	}
	for i := range columns {
		columns[i] = strings.TrimSpace(columns[i])
		if columns[i] == "" {
			columns[i] = fmt.Sprintf("column_%d", i+1)
		}
	}
	var records []json.RawMessage
	for index := 0; ; index++ {
		row, readErr := reader.Read()
		if errors.Is(readErr, io.EOF) {
			if args.Offset > index {
				return nil, nil, false, errors.New("record offset exceeds CSV record count")
			}
			return columns, records, false, nil
		}
		if readErr != nil {
			if truncated && index >= args.Offset+len(records) {
				return nil, nil, false, errors.New("CSV scan limit reached before the requested page; use an earlier offset or split the file")
			}
			return nil, nil, false, fmt.Errorf("invalid CSV record %d: %w", index+1, readErr)
		}
		if len(row) != len(columns) {
			return nil, nil, false, fmt.Errorf("CSV record %d has %d fields; expected %d", index+1, len(row), len(columns))
		}
		if index < args.Offset {
			continue
		}
		encoded, _ := json.Marshal(row)
		if len(encoded) > structuredRowLimit {
			return nil, nil, false, fmt.Errorf("CSV record %d exceeds the 32 KiB row limit", index+1)
		}
		if len(records) == args.Limit {
			return columns, records, true, nil
		}
		records = append(records, encoded)
	}
}

func readJSONLRecords(data []byte, args structuredArgs, truncated bool) ([]json.RawMessage, bool, error) {
	var records []json.RawMessage
	start, index := 0, 0
	for start < len(data) {
		end := bytes.IndexByte(data[start:], '\n')
		lineEnd := len(data)
		if end >= 0 {
			lineEnd = start + end
		}
		line := bytes.TrimSpace(data[start:lineEnd])
		next := lineEnd + 1
		if end < 0 {
			next = lineEnd
		}
		if len(line) > 0 {
			if len(line) > structuredRowLimit {
				return nil, false, fmt.Errorf("JSONL record %d exceeds the 32 KiB row limit", index+1)
			}
			if !json.Valid(line) {
				if truncated && lineEnd == len(data) {
					break
				}
				return nil, false, fmt.Errorf("invalid JSONL record %d", index+1)
			}
			if index >= args.Offset && len(records) < args.Limit {
				records = append(records, append(json.RawMessage(nil), line...))
			} else if index >= args.Offset {
				return records, true, nil
			}
			index++
		}
		start = next
	}
	if truncated {
		if index < args.Offset+len(records) {
			return nil, false, errors.New("JSONL scan limit reached before the requested page; use an earlier offset or split the file")
		}
		return records, true, nil
	}
	if args.Offset > index {
		return nil, false, errors.New("record offset exceeds JSONL record count")
	}
	return records, false, nil
}

func readJSONArrayRecords(data []byte, args structuredArgs, truncated bool) ([]json.RawMessage, bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return nil, false, errors.New("JSON format requires a top-level array; use jsonl for line-delimited records")
	}
	var records []json.RawMessage
	for index := 0; decoder.More(); index++ {
		var record json.RawMessage
		if err := decoder.Decode(&record); err != nil {
			if truncated {
				return nil, false, errors.New("JSON scan limit reached before the requested page; use an earlier offset or split the file")
			}
			return nil, false, fmt.Errorf("invalid JSON array record %d", index+1)
		}
		if len(record) > structuredRowLimit {
			return nil, false, fmt.Errorf("JSON array record %d exceeds the 32 KiB row limit", index+1)
		}
		if index >= args.Offset && len(records) < args.Limit {
			records = append(records, record)
		} else if index >= args.Offset {
			return records, true, nil
		}
	}
	if _, err := decoder.Token(); err != nil {
		if truncated {
			return nil, false, errors.New("JSON scan limit reached before the requested page; use an earlier offset or split the file")
		}
		return nil, false, errors.New("JSON array is not terminated")
	}
	if args.Offset > 0 && len(records) == 0 && !truncated {
		return nil, false, errors.New("record offset exceeds JSON array length")
	}
	return records, truncated, nil
}
