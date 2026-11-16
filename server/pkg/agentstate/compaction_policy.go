package agentstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/multica-ai/multica/server/pkg/llm"
)

const MaxSummaryBytes = 128 << 10

// CompactionPolicy bounds auxiliary generation independently of the model's
// execution capability. A recovery always regenerates the complete summary.
type CompactionPolicy struct {
	MaxOutputTokens      int64 `json:"max_output_tokens"`
	RetryMaxOutputTokens int64 `json:"retry_max_output_tokens"`
}

func (p CompactionPolicy) Resolved() CompactionPolicy {
	if p.MaxOutputTokens == 0 {
		p.MaxOutputTokens = 65536
	}
	if p.RetryMaxOutputTokens == 0 {
		p.RetryMaxOutputTokens = max(131072, p.MaxOutputTokens)
	}
	return p
}

func ParseCompactionPolicy(raw string) (CompactionPolicy, error) {
	p := (CompactionPolicy{}).Resolved()
	if strings.TrimSpace(raw) != "" {
		var configured struct {
			MaxOutputTokens      *int64 `json:"max_output_tokens"`
			RetryMaxOutputTokens *int64 `json:"retry_max_output_tokens"`
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if len(raw) > 4096 || !strings.HasPrefix(strings.TrimSpace(raw), "{") || decoder.Decode(&configured) != nil || decoder.Decode(new(any)) != io.EOF {
			return p, errors.New("native compaction policy must be a JSON object with token budgets")
		}
		if configured.MaxOutputTokens != nil {
			p.MaxOutputTokens = *configured.MaxOutputTokens
		}
		if configured.RetryMaxOutputTokens != nil {
			p.RetryMaxOutputTokens = *configured.RetryMaxOutputTokens
		} else {
			p.RetryMaxOutputTokens = max(131072, p.MaxOutputTokens)
		}
	}
	if p.MaxOutputTokens <= 0 || p.RetryMaxOutputTokens < p.MaxOutputTokens || p.RetryMaxOutputTokens > 10_000_000 {
		return p, errors.New("native summary budgets must be positive, ordered and at most 10000000")
	}
	return p, nil
}

// RetryBudget grows only the generation cap, preserving exactly the selected
// input span. Repricing the complete envelope prevents a recovery from making
// an otherwise valid summary request overflow the context window.
func (p CompactionPolicy) RetryBudget(request llm.Request, caps llm.Capabilities) (llm.Request, bool) {
	next := request
	next.MaxOutputTokens = min(p.Resolved().RetryMaxOutputTokens, caps.MaxOutputTokens)
	if next.MaxOutputTokens <= request.MaxOutputTokens {
		return request, false
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return request, false
	}
	next.MaxOutputTokens = min(next.MaxOutputTokens, caps.ContextTokens-int64(len(raw))-1024)
	if next.MaxOutputTokens <= request.MaxOutputTokens {
		return request, false
	}
	return next, true
}

// ValidateSummaryReplacement checks convergence using the actual next-step
// projection, including retained instructions, objective and job observations.
func (c Checkpoint) ValidateSummaryReplacement(next Checkpoint, maxArguments int) error {
	if err := next.Validate(maxArguments); err != nil {
		return err
	}
	before, _ := json.Marshal(c.ModelMessages())
	after, _ := json.Marshal(next.ModelMessages())
	if len(after) >= len(before) || bytes.Equal(before, after) {
		return errors.New("native summary did not reduce model context")
	}
	return nil
}
