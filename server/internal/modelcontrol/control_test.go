package modelcontrol

import "testing"

func TestParseLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		raw    string
		global int64
		space  int64
	}{
		{"defaults", "", 0, 0},
		{"empty_object", `{}`, 0, 0},
		{"explicitly_disabled", `{"global_tokens_per_minute":0,"workspace_tokens_per_minute":0}`, 0, 0},
		{"global_only", `{"global_tokens_per_minute":4000000}`, 4_000_000, 0},
		{"workspace_only", `{"workspace_tokens_per_minute":1000000}`, 0, 1_000_000},
		{"both_enabled", `{"global_tokens_per_minute":4000000,"workspace_tokens_per_minute":1000000}`, 4_000_000, 1_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits, err := ParseLimits(tc.raw)
			if err != nil || limits.GlobalTokensPerMinute != tc.global || limits.WorkspaceTokensPerMinute != tc.space {
				t.Fatalf("unexpected token limits: %+v error=%v", limits, err)
			}
			if limits.GlobalConcurrent != 16 || limits.WorkspaceConcurrent != 4 || limits.GlobalRequestsPerMinute != 600 || limits.WorkspaceRequestsPerMinute != 60 {
				t.Fatalf("token configuration changed concurrency or request defaults: %+v", limits)
			}
		})
	}
	limits, err := ParseLimits(`{"workspace_concurrent":2}`)
	if err != nil || limits.WorkspaceConcurrent != 2 || limits.GlobalConcurrent != 16 || limits.GlobalTokensPerMinute != 0 || limits.WorkspaceTokensPerMinute != 0 {
		t.Fatalf("partial limits did not retain deployment defaults: %+v %v", limits, err)
	}
	for _, input := range []string{`null`, `[]`, `{"global_concurrent":0}`, `{"workspace_concurrent":0}`, `{"global_requests_per_minute":0}`, `{"workspace_requests_per_minute":0}`, `{"global_tokens_per_minute":-1}`, `{"workspace_tokens_per_minute":-1}`, `{"global_tokens_per_minute":1000000000001}`, `{"workspace_tokens_per_minute":1000000000001}`, `{"unknown":1}`, `{} {}`} {
		if _, err := ParseLimits(input); err == nil {
			t.Fatalf("invalid limit accepted: %s", input)
		}
	}
}
