// Package redact provides functions for detecting and masking secrets
// in agent output before it reaches the database or WebSocket broadcast.
package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// secretPattern pairs a compiled regex with its replacement text.
type secretPattern struct {
	re          *regexp.Regexp
	replacement string
}

// Patterns are checked in order; first match wins per position.
var patterns = []secretPattern{
	// AWS access key IDs (always start with AKIA)
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "[REDACTED AWS KEY]"},

	// AWS secret access keys (40 char base64-ish, preceded by a common separator)
	{regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_?access_?key)\s*[=:]\s*[A-Za-z0-9/+=]{40}`), "[REDACTED AWS SECRET]"},

	// PEM private keys (multi-line)
	{regexp.MustCompile(`(?s)-----BEGIN[A-Z\s]*PRIVATE KEY-----.*?-----END[A-Z\s]*PRIVATE KEY-----`), "[REDACTED PRIVATE KEY]"},

	// GitHub tokens (classic PAT, OAuth, user-to-server, server-to-server, refresh)
	{regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{36,255}\b`), "[REDACTED GITHUB TOKEN]"},

	// GitHub fine-grained personal access tokens use the github_pat_ prefix,
	// which the classic ghp_/gho_/... pattern above does not cover. Without
	// this line a fine-grained PAT emitted in agent output leaks unredacted
	// to the database and WebSocket broadcast.
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,255}\b`), "[REDACTED GITHUB TOKEN]"},

	// OpenAI / Anthropic API keys
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`), "[REDACTED API KEY]"},

	// Slack bot/user/legacy tokens. The char class includes 'e' so the
	// newer xoxe- config/refresh tokens are covered alongside xoxb/p/o/r/a/s.
	{regexp.MustCompile(`\bxox[bporase]-[A-Za-z0-9\-]{10,}\b`), "[REDACTED SLACK TOKEN]"},

	// Slack app-level tokens use the xapp- prefix, which the xox*- rule above
	// does not match. Without this an app-level token echoed in agent output
	// leaks unredacted to the DB / WebSocket broadcast.
	{regexp.MustCompile(`\bxapp-[A-Za-z0-9-]{10,}\b`), "[REDACTED SLACK TOKEN]"},

	// GitLab personal access tokens
	{regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`), "[REDACTED GITLAB TOKEN]"},

	// Google API keys always start with the AIza prefix and are 39 chars total
	// (AIza + 35). Capture and restore the trailing delimiter so keys ending in
	// a non-word character such as '-' are still redacted.
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}([^0-9A-Za-z_-]|$)`), "[REDACTED GOOGLE API KEY]$1"},

	// Stripe secret / restricted live keys (sk_live_ / rk_live_). The sk-
	// rule above only matches the hyphen form used by OpenAI/Anthropic; Stripe
	// uses an underscore, so live keys are not covered without this. Publishable
	// keys (pk_live_) are intentionally excluded — they are not secret.
	{regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{16,}\b`), "[REDACTED STRIPE KEY]"},

	// JWT tokens (three base64url segments)
	{regexp.MustCompile(`\bey[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`), "[REDACTED JWT]"},

	// Generic "Bearer <token>" in output
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9:._~+/=-]+`), "Bearer [REDACTED]"},

	// Connection strings with embedded passwords
	{regexp.MustCompile(`(?i)(?:postgres|mysql|mongodb|redis|amqp)(?:ql)?://[^:\s]+:[^@\s]+@`), "[REDACTED CONNECTION STRING]@"},

	// Generic key=value patterns for common secret env var names
	{regexp.MustCompile(`(?i)(?:API_KEY|API_SECRET|SECRET_KEY|SECRET|ACCESS_TOKEN|AUTH_TOKEN|PRIVATE_KEY|DATABASE_URL|DB_PASSWORD|DB_URL|REDIS_URL|PASSWORD|TOKEN)\s*[=:]\s*\S+`), "[REDACTED CREDENTIAL]"},
}

var diagnosticPatterns = []secretPattern{
	// URLs can carry credentials even when they are not database connection strings.
	{regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^:/@\s]+:[^/@\s]+@`), "${1}[REDACTED]@"},
	{regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/@\s]+@`), "${1}[REDACTED]@"},
}

var diagnosticMessageRolePattern = regexp.MustCompile(`(?i)\\?["']role\\?["']\s*:\s*\\?["'](?:user|assistant|system|developer|tool|model)\\?["']`)

var diagnosticCredentialKeys = []string{
	"proxy-authorization", "authorization", "x-api-key", "set-cookie", "cookie",
	"client-secret", "client_secret", "access-token", "access_token", "refresh-token", "refresh_token",
	"x-task-daemon-token", "x-task-agent-token", "auth-token", "auth_token",
	"api-secret", "api_secret", "secret-key", "secret_key", "private-key", "private_key",
	"db-password", "db_password", "credential", "password", "api-key", "api_key", "secret", "token",
}

var diagnosticRequestKeys = []string{
	"contentblocks", "content_blocks", "messages", "prompt", "request_body", "request-body", "requestbody",
}

// maxRedactDepth bounds the walk in redactValue. Tool inputs are decoded from
// daemon-supplied JSON, so nesting depth is attacker-influenced; without a
// bound a pathologically nested payload would recurse until the stack blows and
// take the process down. Real tool inputs nest a handful of levels at most, so
// this only ever trips on abuse.
const maxRedactDepth = 32

// depthLimitPlaceholder replaces anything below maxRedactDepth. Returning the
// raw value there would hand back an unscrubbed string, which is exactly what
// this package exists to prevent, so the fail-safe direction is to drop it.
const depthLimitPlaceholder = "[REDACTED DEPTH LIMIT]"

// InputMap returns a copy of m with every string value passed through Text,
// including strings nested inside maps and slices.
//
// The nested walk is load-bearing, not defensive tidying: providers record
// structured tool inputs, and Codex records a file edit as
// changes[]{path, diff, content}. A top-level-only pass leaves a credential
// inside a patch body — or the full contents of a deleted .env — untouched on
// its way to the database and the WebSocket broadcast.
func InputMap(m map[string]any) map[string]any {
	return redactMap(m, 0)
}

func redactMap(m map[string]any, depth int) map[string]any {
	if m == nil {
		return nil
	}
	if depth >= maxRedactDepth {
		return map[string]any{"_": depthLimitPlaceholder}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = redactValue(v, depth+1)
	}
	return out
}

// redactValue scrubs a single decoded JSON value, recursing through the
// composite shapes json.Unmarshal produces plus []string, which providers use
// for argv-style inputs.
//
// Composites are copied rather than scrubbed in place: the caller still holds
// the original map and keeps using it after redaction (the daemon handler logs
// and re-reads it), so mutating through the shared reference would be a
// surprise at a distance.
func redactValue(v any, depth int) any {
	if depth >= maxRedactDepth {
		return depthLimitPlaceholder
	}
	switch t := v.(type) {
	case string:
		return Text(t)
	case map[string]any:
		return redactMap(t, depth)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = redactValue(e, depth+1)
		}
		return out
	case []string:
		out := make([]string, len(t))
		for i, e := range t {
			out[i] = Text(e)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, e := range t {
			out[k] = Text(e)
		}
		return out
	default:
		return v
	}
}

// Text scans the input string for known secret patterns and replaces
// matches with safe placeholders.
//
// It deliberately does NOT mask the local home directory. That masking used to
// live here, but it was never a boundary: anyone who can read a transcript
// already sees repository paths, file contents, commands and diffs, so hiding
// one path segment protected nothing while making paths unusable for copy-paste
// and debugging. It was also incoherent about whose home directory it hid —
// Content/Output are redacted in the server's ingest handler, so a hosted
// deployment matched them against the *server's* home, never the machine
// running the agent. Transcript visibility is an authorization concern and is
// handled at that layer, not by string replacement here.
func Text(s string) string {
	for _, p := range patterns {
		s = p.re.ReplaceAllString(s, p.replacement)
	}
	return s
}

// DiagnosticText applies the standard secret patterns plus stricter header,
// key/value, and URL credential masking for local diagnostic output.
func DiagnosticText(s string) string {
	s = redactDiagnosticFields(s, diagnosticRequestKeys, true, "[OMITTED]")
	if diagnosticMessageRolePattern.MatchString(s) {
		s = redactDiagnosticFields(s, []string{"content"}, true, "[OMITTED]")
	}
	s = redactDiagnosticFields(s, diagnosticCredentialKeys, false, "[REDACTED]")
	for _, p := range diagnosticPatterns {
		s = p.re.ReplaceAllString(s, p.replacement)
	}
	return Text(s)
}

// TruncateUTF8 limits the byte length without splitting a UTF-8 rune.
func TruncateUTF8(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	const suffix = "…"
	if limit < len(suffix) {
		end := 0
		for _, r := range s {
			size := utf8.RuneLen(r)
			if end+size > limit {
				break
			}
			end += size
		}
		return s[:end]
	}
	end := limit - len(suffix)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + suffix
}

func redactDiagnosticFields(s string, keys []string, requireQuoted bool, replacement string) string {
	for cursor := 0; cursor < len(s); {
		start, valueStart, valueEnd, fieldKey, ok := findDiagnosticField(s, cursor, keys, requireQuoted)
		if !ok {
			break
		}
		if fieldKey == "cookie" || fieldKey == "set-cookie" {
			if updated, next, handled, changed := redactDiagnosticCookieField(s, valueStart, fieldKey == "set-cookie"); handled {
				if changed {
					s = updated
					cursor = next
					continue
				}
				cursor = next
				if cursor <= start {
					cursor = start + len(fieldKey)
				}
				continue
			}
		}
		if fieldKey == "authorization" || fieldKey == "proxy-authorization" {
			if updated, next, changed := redactDiagnosticAuthorizationField(s, valueStart); changed {
				s = updated
				cursor = next
				continue
			}
		}
		if valueEnd <= valueStart {
			cursor = valueStart
			if cursor <= start {
				cursor = start + len(fieldKey)
			}
			continue
		}
		_, escaped, quoted := diagnosticQuoteAt(s, valueStart)
		replaceStart, replaceEnd := valueStart, valueEnd
		if quoted {
			quoteLength := 1
			if escaped {
				quoteLength = 2
			}
			if valueEnd-valueStart >= quoteLength*2 && s[valueEnd-1] == s[valueStart+quoteLength-1] {
				replaceStart += quoteLength
				replaceEnd -= quoteLength
			}
		}
		s = s[:replaceStart] + replacement + s[replaceEnd:]
		cursor = replaceStart + len(replacement)
	}
	return s
}

func findDiagnosticField(s string, cursor int, keys []string, requireQuoted bool) (fieldStart, valueStart, valueEnd int, fieldKey string, ok bool) {
	lower := asciiLower(s)
	best := len(s)
	bestKey := ""
	for _, key := range keys {
		for offset := cursor; offset < len(s); {
			i := strings.Index(lower[offset:], key)
			if i < 0 {
				break
			}
			i += offset
			if i < best && diagnosticFieldKeyMatches(s, i, key, requireQuoted) {
				best, bestKey = i, key
			}
			offset = i + len(key)
		}
	}
	if best == len(s) {
		return 0, 0, 0, "", false
	}

	keyEnd := best + len(bestKey)
	quoted, escaped, quote := diagnosticKeyQuoteBefore(s, best)
	if quoted {
		keyEnd = skipDiagnosticKeyQuoteAfter(s, keyEnd, escaped, quote)
	}
	for keyEnd < len(s) && (s[keyEnd] == ' ' || s[keyEnd] == '\t') {
		keyEnd++
	}
	if keyEnd >= len(s) || (s[keyEnd] != ':' && s[keyEnd] != '=') {
		return 0, 0, 0, "", false
	}
	valueStart = keyEnd + 1
	for valueStart < len(s) && (s[valueStart] == ' ' || s[valueStart] == '\t' || (requireQuoted && (s[valueStart] == '\r' || s[valueStart] == '\n'))) {
		valueStart++
	}
	if valueStart >= len(s) {
		return best, valueStart, valueStart, bestKey, true
	}
	valueEnd = diagnosticValueEnd(s, valueStart, escaped, quote)
	if requireQuoted && valueStart < len(s) && s[valueStart] != '{' && s[valueStart] != '[' && valueEnd == valueStart {
		return best, valueStart, valueStart, bestKey, true
	}
	return best, valueStart, valueEnd, bestKey, true
}

func asciiLower(s string) string {
	buf := []byte(s)
	for i, b := range buf {
		if b >= 'A' && b <= 'Z' {
			buf[i] = b + ('a' - 'A')
		}
	}
	return string(buf)
}

func diagnosticFieldKeyMatches(s string, i int, key string, requireQuoted bool) bool {
	quoted, escaped, quote := diagnosticKeyQuoteBefore(s, i)
	if requireQuoted && !quoted {
		return false
	}
	if !quoted && i > 0 {
		prev := s[i-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '-' {
			return false
		}
	}
	end := i + len(key)
	if quoted {
		end = skipDiagnosticKeyQuoteAfter(s, end, escaped, quote)
		if end == i+len(key) {
			return false
		}
	}
	for end < len(s) && (s[end] == ' ' || s[end] == '\t') {
		end++
	}
	return end < len(s) && (s[end] == ':' || s[end] == '=')
}

func diagnosticKeyQuoteBefore(s string, i int) (quoted, escaped bool, quote byte) {
	if i > 1 && s[i-2] == '\\' && (s[i-1] == '"' || s[i-1] == '\'') {
		return true, true, s[i-1]
	}
	if i > 0 && (s[i-1] == '"' || s[i-1] == '\'') {
		return true, false, s[i-1]
	}
	return false, false, 0
}

func skipDiagnosticKeyQuoteAfter(s string, end int, escaped bool, quote byte) int {
	if escaped {
		if end+1 < len(s) && s[end] == '\\' && s[end+1] == quote {
			return end + 2
		}
		return end
	}
	if end < len(s) && s[end] == quote {
		return end + 1
	}
	return end
}

func diagnosticValueEnd(s string, start int, escaped bool, keyQuote byte) int {
	if start >= len(s) {
		return start
	}
	if quote, escaped, ok := diagnosticQuoteAt(s, start); ok {
		for i := start + map[bool]int{true: 2, false: 1}[escaped]; i < len(s); i++ {
			if s[i] != quote {
				continue
			}
			slashes := precedingBackslashes(s, i)
			if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
				return i + 1
			}
		}
		return len(s)
	}
	if s[start] == '{' || s[start] == '[' {
		return diagnosticContainerEnd(s, start, escaped, keyQuote)
	}
	for i := start; i < len(s); i++ {
		if s[i] == ',' || s[i] == '}' || s[i] == ']' || s[i] == '\r' || s[i] == '\n' || s[i] == ';' || s[i] == '&' || s[i] == ' ' || s[i] == '\t' {
			return i
		}
	}
	return len(s)
}

type diagnosticRedactionSpan struct {
	start int
	end   int
}

func redactDiagnosticCookieField(s string, start int, setCookie bool) (string, int, bool, bool) {
	lineEnd := len(s)
	if end := strings.IndexByte(s[start:], '\n'); end >= 0 {
		lineEnd = start + end
	}
	spans := make([]diagnosticRedactionSpan, 0, 2)
	handled := false
	position := start
	for position < lineEnd {
		for position < lineEnd && (s[position] == ' ' || s[position] == '\t') {
			position++
		}
		if position >= lineEnd {
			break
		}
		if setCookie && hasDiagnosticPrefix(s[position:lineEnd], "expires=") {
			handled = true
			position += len("expires=")
			valueStart := position
			weekdayCommaSeen := false
			for position < lineEnd {
				if s[position] == ';' {
					position++
					break
				}
				if s[position] == ',' {
					if !weekdayCommaSeen && isDiagnosticWeekday(s[valueStart:position]) {
						weekdayCommaSeen = true
						position++
						continue
					}
					position++
					break
				}
				position++
			}
			continue
		}
		nameStart := position
		for position < lineEnd && isDiagnosticCookieNameByte(s[position]) {
			position++
		}
		if position == nameStart {
			break
		}
		name := asciiLower(s[nameStart:position])
		if position >= lineEnd || s[position] != '=' {
			if setCookie && isDiagnosticCookieAttribute(name) {
				handled = true
				for position < lineEnd && (s[position] == ' ' || s[position] == '\t' || s[position] == ';' || s[position] == ',') {
					position++
				}
				continue
			}
			break
		}
		handled = true
		position++
		for position < lineEnd && (s[position] == ' ' || s[position] == '\t') {
			position++
		}
		valueStart := position
		valueEnd := position
		if quote, escaped, ok := diagnosticQuoteAt(s, position); ok {
			valueEnd = diagnosticQuotedValueEnd(s, position, quote, escaped, lineEnd)
		} else {
			for valueEnd < lineEnd && s[valueEnd] != ';' && s[valueEnd] != ',' && s[valueEnd] != '\r' && s[valueEnd] != '\n' && s[valueEnd] != ' ' && s[valueEnd] != '\t' {
				valueEnd++
			}
		}
		if valueEnd <= valueStart {
			if position < lineEnd && (s[position] == ';' || s[position] == ',') {
				position++
				continue
			}
			break
		}
		if !setCookie || !isDiagnosticCookieAttribute(name) {
			spans = append(spans, diagnosticRedactionSpan{start: valueStart, end: valueEnd})
		}
		position = valueEnd
		for position < lineEnd && (s[position] == ' ' || s[position] == '\t') {
			position++
		}
		if position < lineEnd && (s[position] == ';' || s[position] == ',') {
			position++
			continue
		}
		break
	}
	if len(spans) == 0 {
		return s, position, handled, false
	}
	updated, next := applyDiagnosticRedactionSpans(s, spans, "[REDACTED]")
	return updated, next, true, true
}

func redactDiagnosticAuthorizationField(s string, start int) (string, int, bool) {
	lineEnd := len(s)
	if end := strings.IndexByte(s[start:], '\n'); end >= 0 {
		lineEnd = start + end
	}
	position := start
	for position < lineEnd && (s[position] == ' ' || s[position] == '\t') {
		position++
	}
	if position >= lineEnd || isDiagnosticAuthorizationValueBoundary(s, position, lineEnd) {
		return s, position, false
	}
	firstEnd := diagnosticAuthorizationTokenEnd(s, position, lineEnd)
	if firstEnd <= position {
		return s, position, false
	}
	if !isDiagnosticAuthorizationScheme(s[position:firstEnd]) && !hasDiagnosticAuthorizationParameter(s, firstEnd, lineEnd) {
		return s, position, false
	}
	position = firstEnd
	spans := make([]diagnosticRedactionSpan, 0, 2)
	for position < lineEnd {
		for position < lineEnd && (s[position] == ' ' || s[position] == '\t' || s[position] == ',') {
			position++
		}
		if position >= lineEnd {
			break
		}
		nameStart := position
		for position < lineEnd && isDiagnosticAuthorizationNameByte(s[position]) {
			position++
		}
		if position < lineEnd && s[position] == '=' {
			position++
			for position < lineEnd && (s[position] == ' ' || s[position] == '\t') {
				position++
			}
			valueStart := position
			valueEnd := diagnosticAuthorizationTokenEnd(s, position, lineEnd)
			if valueEnd <= valueStart {
				break
			}
			spans = append(spans, diagnosticRedactionSpan{start: valueStart, end: valueEnd})
			position = valueEnd
			continue
		}
		if len(spans) > 0 {
			break
		}
		valueStart := nameStart
		valueEnd := diagnosticAuthorizationTokenEnd(s, valueStart, lineEnd)
		if valueEnd <= valueStart {
			break
		}
		spans = append(spans, diagnosticRedactionSpan{start: valueStart, end: valueEnd})
		position = valueEnd
		break
	}
	if len(spans) == 0 {
		return s, position, false
	}
	updated, next := applyDiagnosticRedactionSpans(s, spans, "[REDACTED]")
	return updated, next, true
}

func diagnosticQuotedValueEnd(s string, start int, quote byte, escaped bool, limit int) int {
	openingLength := 1
	if escaped {
		openingLength = 2
	}
	for i := start + openingLength; i < limit; i++ {
		if s[i] == quote {
			slashes := precedingBackslashes(s, i)
			if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
				return i + 1
			}
		}
	}
	return limit
}

func diagnosticAuthorizationTokenEnd(s string, start, limit int) int {
	if quote, escaped, ok := diagnosticQuoteAt(s, start); ok {
		return diagnosticQuotedValueEnd(s, start, quote, escaped, limit)
	}
	for end := start; end < limit; end++ {
		if isDiagnosticAuthorizationValueBoundary(s, end, limit) {
			return end
		}
	}
	return limit
}

func applyDiagnosticRedactionSpans(s string, spans []diagnosticRedactionSpan, replacement string) (string, int) {
	var builder strings.Builder
	builder.Grow(len(s))
	previous := 0
	cursor := 0
	for _, span := range spans {
		builder.WriteString(s[previous:span.start])
		builder.WriteString(replacement)
		previous = span.end
		cursor = builder.Len()
	}
	builder.WriteString(s[previous:])
	return builder.String(), cursor
}

func hasDiagnosticAuthorizationParameter(s string, start, limit int) bool {
	position := start
	for position < limit && (s[position] == ' ' || s[position] == '\t' || s[position] == ',') {
		position++
	}
	nameStart := position
	for position < limit && isDiagnosticAuthorizationNameByte(s[position]) {
		position++
	}
	if position == nameStart || position >= limit || s[position] != '=' {
		return false
	}
	position++
	for position < limit && (s[position] == ' ' || s[position] == '\t') {
		position++
	}
	return diagnosticAuthorizationTokenEnd(s, position, limit) > position
}

func isDiagnosticAuthorizationScheme(value string) bool {
	switch asciiLower(value) {
	case "basic", "bearer", "token", "apikey", "api-key", "digest", "hmac", "hmac-sha256", "aws4-hmac-sha256", "oauth", "negotiate", "ntlm", "hawk", "dpop", "vapid", "bot", "ssws":
		return true
	default:
		return false
	}
}

func isDiagnosticAuthorizationValueBoundary(s string, position, limit int) bool {
	if position >= limit {
		return true
	}
	if _, _, ok := diagnosticQuoteAt(s, position); ok {
		return true
	}
	switch s[position] {
	case '[', '{', ',', ';', '}', ']', '&', '\r', '\n', ' ', '\t':
		return true
	default:
		return false
	}
}

func isDiagnosticWeekday(value string) bool {
	switch asciiLower(strings.TrimSpace(value)) {
	case "mon", "tue", "wed", "thu", "fri", "sat", "sun":
		return true
	default:
		return false
	}
}

func hasDiagnosticPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && asciiLower(s[:len(prefix)]) == prefix
}

func isDiagnosticCookieNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func isDiagnosticCookieAttribute(name string) bool {
	switch name {
	case "path", "domain", "expires", "max-age", "samesite", "secure", "httponly", "partitioned":
		return true
	default:
		return false
	}
}

func isDiagnosticAuthorizationSeparator(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func isDiagnosticAuthorizationNameByte(b byte) bool {
	return isDiagnosticCookieNameByte(b) || b == '~' || b == '.'
}

func diagnosticQuoteAt(s string, i int) (quote byte, escaped, ok bool) {
	if i < len(s) && (s[i] == '"' || s[i] == '\'') {
		return s[i], false, true
	}
	if i+1 < len(s) && s[i] == '\\' && (s[i+1] == '"' || s[i+1] == '\'') {
		return s[i+1], true, true
	}
	return 0, false, false
}

func diagnosticContainerEnd(s string, start int, escaped bool, keyQuote byte) int {
	stack := []byte{s[start]}
	inString := false
	quote := keyQuote
	if quote == 0 {
		quote = diagnosticContainerQuote(s, start)
	}
	for i := start + 1; i < len(s); i++ {
		if inString {
			if s[i] == quote {
				slashes := precedingBackslashes(s, i)
				if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
					inString = false
				}
			}
			continue
		}
		if s[i] == quote {
			slashes := precedingBackslashes(s, i)
			if (escaped && slashes == 1) || (!escaped && slashes%2 == 0) {
				inString = true
			}
			continue
		}
		if s[i] == '{' || s[i] == '[' {
			stack = append(stack, s[i])
		} else if s[i] == '}' || s[i] == ']' {
			if len(stack) > 0 && ((stack[len(stack)-1] == '{' && s[i] == '}') || (stack[len(stack)-1] == '[' && s[i] == ']')) {
				stack = stack[:len(stack)-1]
				if len(stack) == 0 {
					return i + 1
				}
			}
		}
	}
	return len(s)
}

func diagnosticContainerQuote(s string, start int) byte {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n', '{', '[', '}', ']', ',', ':':
			continue
		case '"', '\'':
			return s[i]
		default:
			return '"'
		}
	}
	return '"'
}

func precedingBackslashes(s string, i int) int {
	count := 0
	for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
		count++
	}
	return count
}
