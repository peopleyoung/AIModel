package service

import "testing"

func TestDataProcessPublishedReviewStatusUsesDatabaseValues(t *testing.T) {
	allowed := map[string]bool{
		"unknown":  true,
		"pending":  true,
		"approved": true,
		"rejected": true,
	}
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "pending", input: "pending", want: "pending"},
		{name: "approved", input: "approved", want: "approved"},
		{name: "empty defaults to pending", input: "", want: "pending"},
		{name: "unknown defaults to pending", input: "unknown", want: "pending"},
		{name: "rejected defaults to pending", input: "rejected", want: "pending"},
		{name: "invalid defaults to pending", input: "invalid", want: "pending"},
		{name: "legacy unreviewed defaults to pending", input: "unreviewed", want: "pending"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeDataProcessingReviewStatus(tc.input)
			if got != tc.want {
				t.Fatalf("normalizeDataProcessingReviewStatus(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if !allowed[got] {
				t.Fatalf("published review status %q is outside the database constraint", got)
			}
			if got == "unreviewed" {
				t.Fatal("published review status must not be unreviewed")
			}
		})
	}
}
