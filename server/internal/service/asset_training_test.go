package service

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"strings"
	"testing"
)

func TestTrainingSpecCanonicalConfigAndConstraints(t *testing.T) {
	d := trainingexec.Descriptor{ID: "test", CodeSHA256: strings.Repeat("a", 64), EnvironmentSHA256: strings.Repeat("b", 64)}
	spec := TrainingSpec{RunnerID: d.ID, CodeSHA256: d.CodeSHA256, EnvironmentSHA256: d.EnvironmentSHA256, OutputName: "candidate", Config: json.RawMessage(`{ "seed": 3, "epochs": 2 }`)}
	if err := normalizeTrainingSpec(&spec, d); err != nil || string(spec.Config) != `{"epochs":2,"seed":3}` || spec.TimeoutSeconds != 86400 {
		t.Fatalf("normalized %+v %v", spec, err)
	}
	for _, config := range []string{`{} {}`, `null`, `[]`, `{"nested":{"api-key":"secret"}}`, `{"PASSWORD":"secret"}`, strings.Repeat(`[`, 40) + `0` + strings.Repeat(`]`, 40)} {
		current := spec
		current.Config = json.RawMessage(config)
		if normalizeTrainingSpec(&current, d) == nil {
			t.Fatalf("accepted %s", config)
		}
	}
	for _, change := range []func(*TrainingSpec){func(s *TrainingSpec) { s.TimeoutSeconds = 10 }, func(s *TrainingSpec) { s.OutputName = "" }, func(s *TrainingSpec) { s.Evaluation = &TrainingReference{} }, func(s *TrainingSpec) { s.EnvironmentSHA256 = "different" }} {
		s := spec
		change(&s)
		if normalizeTrainingSpec(&s, d) == nil {
			t.Fatal("invalid spec accepted")
		}
	}
}
