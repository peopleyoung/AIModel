package llm

import "errors"

// StepFailure exposes bounded, allowlisted diagnostics without an executable
// partial response. Its underlying cause is available only through Unwrap.
type StepFailure struct {
	cause           error
	Termination     string
	MaxOutputTokens int64
	Usage           *Usage
}

func (e *StepFailure) Error() string { return "llm: " + FailureCode(e.cause) }
func (e *StepFailure) Unwrap() error { return e.cause }

func stepFailure(err error, reason string, limit int64, usage *Usage) error {
	if err == nil {
		return nil
	}
	var quota *QuotaError
	if errors.As(err, &quota) {
		reason = quota.Reason
	}
	switch reason {
	case "minute_budget", "concurrency", "request_exceeds_minute_budget", "stop", "tool_calls", "length", "max_output_tokens", "content_filter", "completed", "incomplete", "failed", "refusal", "stream_interrupted":
	default:
		reason = "unknown"
	}
	return &StepFailure{cause: err, Termination: reason, MaxOutputTokens: limit, Usage: usage}
}

// FailureDetails is safe for structured logs. The original cause is excluded.
func FailureDetails(err error) (string, int64, *Usage) {
	var failure *StepFailure
	if errors.As(err, &failure) {
		return failure.Termination, failure.MaxOutputTokens, failure.Usage
	}
	return "unknown", 0, nil
}
