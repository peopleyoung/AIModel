package preannotation

import (
	"strings"
	"testing"
)

func TestImportGateRejectsIncompleteAndInvalidImageBatches(t *testing.T) {
	base := Workflow{ID: "workflow-1", Status: StatusValidating, ExpectedItems: 2, AllowedLabels: map[string]bool{"copper": true}, Items: []Item{
		{AttachmentID: "a1", Filename: "one.jpg", SHA256: strings.Repeat("a", 64), Frame: 0, Width: 100, Height: 80, Status: ItemDetected, Coverage: []Region{{X: 0, Y: 0, Width: 100, Height: 80}}, Annotations: []Box{{Label: "copper", X1: 1, Y1: 2, X2: 20, Y2: 30}}},
		{AttachmentID: "a2", Filename: "two.jpg", SHA256: strings.Repeat("b", 64), Frame: 1, Width: 100, Height: 80, Status: ItemNoDetection, Coverage: []Region{{X: 0, Y: 0, Width: 100, Height: 80}}},
	}}
	if err := base.ValidateForImport(); err != nil {
		t.Fatalf("complete manifest should pass import gate: %v", err)
	}

	tests := []struct {
		name string
		edit func(*Workflow)
	}{
		{"missing image", func(w *Workflow) { w.Items = w.Items[:1] }},
		{"unread image", func(w *Workflow) { w.Items[1].Status = ItemUnread }},
		{"failed image", func(w *Workflow) { w.Items[1].Status = ItemFailed }},
		{"missing coverage", func(w *Workflow) { w.Items[1].Coverage = nil }},
		{"partial coverage", func(w *Workflow) { w.Items[1].Coverage = []Region{{Width: 50, Height: 80}} }},
		{"detected without box", func(w *Workflow) { w.Items[0].Annotations = nil }},
		{"non-contiguous frames", func(w *Workflow) { w.Items[1].Frame = 8 }},
		{"wrong label", func(w *Workflow) { w.Items[0].Annotations[0].Label = "unknown" }},
		{"out of bounds box", func(w *Workflow) { w.Items[0].Annotations[0].X2 = 101 }},
		{"no-detection with box", func(w *Workflow) { w.Items[1].Annotations = []Box{{Label: "copper", X1: 1, Y1: 2, X2: 20, Y2: 30}} }},
		{"duplicate frame", func(w *Workflow) { w.Items[1].Frame = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workflow := base
			workflow.Items = append([]Item(nil), base.Items...)
			workflow.Items[0].Annotations = append([]Box(nil), base.Items[0].Annotations...)
			tt.edit(&workflow)
			if err := workflow.ValidateForImport(); err == nil {
				t.Fatal("incomplete or malformed workflow passed the import gate")
			}
		})
	}
}

func TestWorkflowTransitionAndImportIdempotencyAreStable(t *testing.T) {
	if !CanTransition(StatusAnnotating, StatusValidating) || CanTransition(StatusAnnotating, StatusImporting) || CanTransition(StatusReadyForHumanReview, StatusAnnotating) {
		t.Fatal("workflow transition gate allowed an invalid phase change")
	}
	key, err := ImportIdempotencyKey("workflow-1", strings.Repeat("c", 64))
	if err != nil || !strings.HasPrefix(key, "preannotation:") {
		t.Fatalf("valid source identity should produce an import key: %q, %v", key, err)
	}
	other, _ := ImportIdempotencyKey("workflow-1", strings.Repeat("d", 64))
	if key == other {
		t.Fatal("different source manifests must not reuse an import key")
	}
}
