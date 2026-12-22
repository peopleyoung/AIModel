package daemon

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/redact"
)

const (
	harnessDiagnosticMaxInputBytes = 1 << 20
	harnessDiagnosticMaxLines      = 4096
	harnessDiagnosticMaxRawLine    = 4096
	harnessDiagnosticMaxLineBytes  = 1024
	harnessDiagnosticTailBytes     = 8 << 10
	harnessDiagnosticTailLines     = 40
	harnessDiagnosticMaxErrorChain = 6
	harnessDiagnosticErrorBytes    = 384
)

var harnessRequestBlockStartPattern = regexp.MustCompile(`(?i)(?:\\?["'](?:messages|contentblocks|content_blocks|prompt|request_body|request-body|requestbody|content)\\?["']\s*:\s*)([\[{])`)
var harnessRequestFieldPendingPattern = regexp.MustCompile(`(?i)(?:\\?["'](?:messages|contentblocks|content_blocks|prompt|request_body|request-body|requestbody|content)\\?["']\s*:\s*)$`)
var harnessPrivateKeyBeginPattern = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
var harnessPrivateKeyEndPattern = regexp.MustCompile(`(?i)-----END [A-Z0-9 ]*PRIVATE KEY-----`)
var harnessLogBoundaryPattern = regexp.MustCompile(`(?i)^\s*(?:ERROR\b|WARN\b|INFO\b|DEBUG\b|time=|level=(?:ERROR|WARN|INFO|DEBUG)\b|\d{4}[-/]\d{2}[-/]\d{2}[T /]|@[a-z0-9_.@/-]+:|Harness RPC\b|failed to parse request body\b|\{\s*"(?:status|type|error)"\s*:)`)
var harnessTruncatedCredentialPattern = regexp.MustCompile(`(?i)(\b(?:gh[pours]_|github_pat_|xox[bporase]-|xapp-|glpat-|sk-|(?:sk|rk)_live_|AKIA|AIza|ey[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]*){0,2})[A-Za-z0-9_.:/@+-]*$)`)
var harnessTruncatedURLPattern = regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://[^\s]*$)`)

type harnessDiagnosticWriter struct {
	mu                  sync.Mutex
	logger              *slog.Logger
	taskID              string
	pending             []byte
	lineOverflow        bool
	capturedBytes       int
	capturedLines       int
	tail                []string
	tailBytes           int
	requestDepth        int
	requestEscaped      bool
	requestQuote        byte
	requestFieldPending bool
	pemPrivateKey       bool
	truncated           bool
}

func newHarnessDiagnosticWriter(logger *slog.Logger, taskID string) *harnessDiagnosticWriter {
	return &harnessDiagnosticWriter{logger: logger, taskID: taskID, pending: make([]byte, 0, harnessDiagnosticMaxRawLine)}
}

func (w *harnessDiagnosticWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for _, b := range p {
		if w.capturedBytes >= harnessDiagnosticMaxInputBytes {
			w.truncated = true
		} else {
			w.capturedBytes++
		}
		if b == '\n' {
			w.flushLineLocked()
			continue
		}
		if b == '\r' {
			continue
		}
		if len(w.pending) < harnessDiagnosticMaxRawLine {
			w.pending = append(w.pending, b)
		} else {
			w.lineOverflow = true
		}
	}
	return n, nil
}

func (w *harnessDiagnosticWriter) flushLineLocked() {
	if w.capturedLines < harnessDiagnosticMaxLines {
		w.capturedLines++
	} else {
		w.truncated = true
	}
	line := string(w.pending)
	w.pending = w.pending[:0]
	wasOverflow := w.lineOverflow
	if wasOverflow {
		line = redactTruncatedDiagnosticSuffix(line)
		line += " [line truncated]"
		w.lineOverflow = false
		w.truncated = true
	}
	if w.pemPrivateKey {
		if harnessPrivateKeyEndPattern.MatchString(line) {
			w.pemPrivateKey = false
		}
		return
	}
	if harnessPrivateKeyBeginPattern.MatchString(line) {
		if !harnessPrivateKeyEndPattern.MatchString(line) {
			w.pemPrivateKey = true
		}
		w.appendTailLocked("[REDACTED PRIVATE KEY]")
		return
	}
	if w.requestDepth > 0 {
		if harnessLogBoundaryPattern.MatchString(line) {
			w.requestDepth = 0
			w.requestEscaped = false
			w.requestQuote = 0
		} else if wasOverflow {
			w.requestDepth = 0
			w.requestEscaped = false
			w.requestQuote = 0
			return
		} else {
			w.requestDepth += diagnosticContainerDelta(line, w.requestEscaped, w.requestQuote)
			if w.requestDepth <= 0 {
				w.requestDepth = 0
				w.requestEscaped = false
				w.requestQuote = 0
			}
			return
		}
	}
	if w.requestFieldPending {
		w.requestFieldPending = false
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !harnessLogBoundaryPattern.MatchString(trimmed) {
			if !wasOverflow && (trimmed[0] == '[' || trimmed[0] == '{') {
				w.requestEscaped, w.requestQuote = diagnosticContainerStyle(trimmed, 0)
				w.requestDepth = diagnosticContainerDepth(trimmed, w.requestEscaped, w.requestQuote)
				if w.requestDepth <= 0 {
					w.requestDepth = 0
					w.requestEscaped = false
					w.requestQuote = 0
				}
				w.appendTailLocked("[OMITTED]")
				return
			}
			w.appendTailLocked("[OMITTED]")
			return
		}
	}
	if matches := harnessRequestBlockStartPattern.FindAllStringSubmatchIndex(line, -1); len(matches) > 0 {
		depth := 0
		var escaped bool
		var quote byte
		for _, match := range matches {
			matchedQuote, matchedEscaped, ok := harnessDiagnosticQuoteAt(line, match[0])
			if !ok {
				continue
			}
			candidate := diagnosticContainerDepth(line[match[2]:], matchedEscaped, matchedQuote)
			if candidate > 0 {
				depth = candidate
				escaped = matchedEscaped
				quote = matchedQuote
			}
		}
		if wasOverflow {
			w.requestDepth = 0
			w.requestEscaped = false
			w.requestQuote = 0
		} else {
			w.requestDepth = depth
			w.requestEscaped = escaped
			w.requestQuote = quote
		}
	} else if harnessRequestFieldPendingPattern.MatchString(strings.TrimSpace(line)) {
		w.requestFieldPending = true
	}
	line = sanitizeHarnessDiagnosticText(line)
	if line == "" {
		return
	}
	if len(line) > harnessDiagnosticMaxLineBytes {
		line = truncateHarnessDiagnosticText(line, harnessDiagnosticMaxLineBytes)
		w.truncated = true
	}
	w.appendTailLocked(line)
}

func harnessDiagnosticQuoteAt(value string, position int) (quote byte, escaped, ok bool) {
	if position < len(value) && (value[position] == '"' || value[position] == '\'') {
		return value[position], false, true
	}
	if position+1 < len(value) && value[position] == '\\' && (value[position+1] == '"' || value[position+1] == '\'') {
		return value[position+1], true, true
	}
	return 0, false, false
}

func (w *harnessDiagnosticWriter) appendTailLocked(line string) {
	if len(line)+1 > harnessDiagnosticTailBytes {
		line = truncateHarnessDiagnosticText(line, harnessDiagnosticTailBytes-1)
	}
	w.tail = append(w.tail, line)
	w.tailBytes += len(line) + 1
	for len(w.tail) > harnessDiagnosticTailLines || w.tailBytes > harnessDiagnosticTailBytes {
		w.tailBytes -= len(w.tail[0]) + 1
		w.tail = w.tail[1:]
	}
}

func sanitizeHarnessDiagnosticText(value string) string {
	value = redact.DiagnosticText(value)
	var builder strings.Builder
	for _, r := range value {
		if r == '\t' || (r >= 0x20 && r != 0x7f) {
			builder.WriteRune(r)
		}
	}
	return strings.TrimSpace(builder.String())
}

func truncateHarnessDiagnosticText(value string, limit int) string {
	return redact.TruncateUTF8(value, limit)
}

func (w *harnessDiagnosticWriter) stderrTail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.tail, "\n")
}

func (w *harnessDiagnosticWriter) finalize() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) > 0 || w.lineOverflow {
		w.flushLineLocked()
	}
}

func (w *harnessDiagnosticWriter) recordFailure(err error) {
	if w.logger == nil {
		return
	}
	stage := "unknown"
	method := ""
	var stageErr *agent.HarnessStageError
	if errors.As(err, &stageErr) {
		stage = stageErr.Stage
		method = stageErr.Method
	}
	var rpcErr *agent.HarnessRPCError
	if errors.As(err, &rpcErr) {
		method = rpcErr.Method
	}
	w.mu.Lock()
	fields := []any{
		"task_id", w.taskID,
		"stage", stage,
		"error_chain", summarizeHarnessError(err),
		"stderr_tail", strings.Join(w.tail, "\n"),
		"stderr_captured_bytes", w.capturedBytes,
		"stderr_captured_lines", w.capturedLines,
		"stderr_truncated", w.truncated,
	}
	w.mu.Unlock()
	if method != "" {
		fields = append(fields, "rpc_method", method)
	}
	if rpcErr != nil {
		fields = append(fields, "rpc_code", rpcErr.Code)
	}
	if isCancellationOnly(err) {
		w.logger.Info("Harness execution cancelled", fields...)
		return
	}
	w.logger.Error("Harness execution failed", fields...)
}

func isCancellationOnly(err error) bool {
	if err == nil {
		return false
	}
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		children := many.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !isCancellationOnly(child) {
				return false
			}
		}
		return true
	}
	if next := errors.Unwrap(err); next != nil {
		return isCancellationOnly(next)
	}
	return errors.Is(err, context.Canceled)
}

func summarizeHarnessError(err error) []string {
	chain := make([]string, 0, harnessDiagnosticMaxErrorChain)
	queue := []error{err}
	visited := 0
	for len(queue) > 0 && len(chain) < harnessDiagnosticMaxErrorChain && visited < harnessDiagnosticMaxErrorChain*4 {
		visited++
		current := queue[0]
		queue = queue[1:]
		if current == nil {
			continue
		}
		if many, ok := current.(interface{ Unwrap() []error }); ok {
			queue = append(queue, many.Unwrap()...)
			continue
		}
		message := sanitizeHarnessDiagnosticText(current.Error())
		if len(message) > harnessDiagnosticErrorBytes {
			message = truncateHarnessDiagnosticText(message, harnessDiagnosticErrorBytes)
		}
		if message != "" && message != "AIModel 智能引擎执行失败" {
			chain = append(chain, message)
		}
		if next := errors.Unwrap(current); next != nil {
			queue = append(queue, next)
		}
	}
	return chain
}

func redactTruncatedDiagnosticSuffix(line string) string {
	for _, pattern := range []*regexp.Regexp{harnessTruncatedCredentialPattern, harnessTruncatedURLPattern} {
		if match := pattern.FindStringIndex(line); match != nil {
			line = line[:match[0]] + "[REDACTED TRUNCATED VALUE]"
		}
	}
	return line
}

func diagnosticContainerDelta(value string, escaped bool, quote byte) int {
	depth := 0
	inString := false
	if quote == 0 {
		_, quote = diagnosticContainerStyle(value, 0)
	}
	for i := 0; i < len(value); i++ {
		if inString {
			if value[i] == quote {
				slashes := diagnosticBackslashesBefore(value, i)
				if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
					inString = false
				}
			}
			continue
		}
		if value[i] == quote {
			slashes := diagnosticBackslashesBefore(value, i)
			if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
				inString = true
			}
			continue
		}
		switch value[i] {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return depth
}

func diagnosticContainerDepth(value string, escaped bool, quote byte) int {
	depth := 0
	inString := false
	if quote == 0 {
		_, quote = diagnosticContainerStyle(value, 0)
	}
	for i := 0; i < len(value); i++ {
		if inString {
			if value[i] == quote {
				slashes := diagnosticBackslashesBefore(value, i)
				if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
					inString = false
				}
			}
			continue
		}
		if value[i] == quote {
			slashes := diagnosticBackslashesBefore(value, i)
			if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
				inString = true
			}
			continue
		}
		switch value[i] {
		case '{', '[':
			depth++
		case '}', ']':
			if depth > 0 {
				depth--
				if depth == 0 {
					return 0
				}
			}
		}
	}
	return depth
}

func diagnosticContainerStyle(value string, start int) (bool, byte) {
	for i := start + 1; i < len(value); i++ {
		if value[i] == ' ' || value[i] == '\t' || value[i] == '\r' || value[i] == '\n' || value[i] == '{' || value[i] == '[' || value[i] == '}' || value[i] == ']' || value[i] == ',' || value[i] == ':' {
			continue
		}
		if value[i] == '\\' && i+1 < len(value) && (value[i+1] == '"' || value[i+1] == '\'') {
			return true, value[i+1]
		}
		if value[i] == '"' || value[i] == '\'' {
			return false, value[i]
		}
		return false, '"'
	}
	return false, '"'
}

func diagnosticBackslashesBefore(value string, i int) int {
	count := 0
	for j := i - 1; j >= 0 && value[j] == '\\'; j-- {
		count++
	}
	return count
}
