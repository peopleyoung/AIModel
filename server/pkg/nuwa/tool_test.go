package nuwa

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestExtractionToolAnswerSchema(t *testing.T) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(Extraction.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		input string
		valid bool
	}{
		{
			name:  "one classification card",
			input: `{"action":"answer","revision":4,"arguments":{"task_id":"C2#fixture","result":{"answers":[{"index":1,"q1":"是","q2":"否","q3":"否","parent":"无"}]},"reason":"MAT-fixture#P01"}}`,
			valid: true,
		},
		{
			name:  "missing reason",
			input: `{"action":"answer","revision":4,"arguments":{"task_id":"C2#fixture","result":{"answers":[]}}}`,
		},
		{
			name:  "blank reason",
			input: `{"action":"answer","revision":4,"arguments":{"task_id":"C2#fixture","result":{"answers":[]},"reason":"  "}}`,
		},
		{
			name:  "batch wrapper",
			input: `{"action":"answer","revision":4,"arguments":{"items":[{"task_id":"C2#fixture","result":{},"reason":"MAT-fixture#P01"}]}}`,
		},
		{
			name:  "null result",
			input: `{"action":"answer","revision":4,"arguments":{"task_id":"C2#fixture","result":null,"reason":"MAT-fixture#P01"}}`,
		},
		{
			name:  "missing revision",
			input: `{"action":"answer","arguments":{"task_id":"C2#fixture","result":{},"reason":"MAT-fixture#P01"}}`,
		},
		{
			name:  "read pending cards",
			input: `{"action":"tasks"}`,
			valid: true,
		},
		{
			name:  "resume first build phase",
			input: `{"action":"build","revision":5,"arguments":{"phase":1}}`,
			valid: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var input any
			if err := json.Unmarshal([]byte(test.input), &input); err != nil {
				t.Fatal(err)
			}
			if err := resolved.Validate(input); (err == nil) != test.valid {
				t.Fatalf("want valid=%t, got %v", test.valid, err)
			}
		})
	}
}
