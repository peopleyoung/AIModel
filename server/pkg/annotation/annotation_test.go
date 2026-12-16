package annotation

import (
	"bytes"
	"encoding/json"
	"image/png"
	"testing"
)

func TestValidateSpecAndAllGeometries(t *testing.T) {
	spec, err := ValidateSpec(SpecPayload{
		SpecVersion:   "v1",
		Instructions:  "Annotate surface defects on industrial parts",
		GeometryTypes: []string{GeomBBox, GeomPolygon, GeomMask},
		AllowEmpty:    true,
		Labels: []LabelDefinition{
			{ID: "scratch", Name: "Scratch", Color: "#EF4444", Hotkey: "1"},
			{ID: "dent", Name: "Dent", Color: "#3B82F6", Hotkey: "2"},
			{ID: "oil", Name: "Oil Stain", Color: "#22C55E", Hotkey: "3"},
		},
	})
	if err != nil {
		t.Fatalf("ValidateSpec failed: %v", err)
	}
	if spec.Labels[0].Color != "#ef4444" {
		t.Fatalf("expected lowercase hex color, got %q", spec.Labels[0].Color)
	}

	// Build a 10x10 column-major mask with a 2x2 foreground block at x in [2,3], y in [4,5].
	// Pixels in column-major order (height=10):
	// col 0 (10 zeros), col 1 (10 zeros), col 2: 4 zeros, 2 ones, 4 zeros,
	// col 3: 4 zeros, 2 ones, 4 zeros, cols 4..9 (60 zeros).
	runs := []int{24, 2, 8, 2, 64}
	encoded := EncodeCocoRLE(runs)
	decoded, err := DecodeCocoRLE(encoded)
	if err != nil {
		t.Fatalf("DecodeCocoRLE failed: %v", err)
	}
	if len(decoded) != len(runs) {
		t.Fatalf("decoded len %d != %d", len(decoded), len(runs))
	}
	for i := range runs {
		if decoded[i] != runs[i] {
			t.Fatalf("run[%d] = %d, want %d", i, decoded[i], runs[i])
		}
	}

	marks, err := ValidateMarks(spec, 10, 10, []Mark{
		{ID: "b1", LabelID: "scratch", Type: GeomBBox, BBox: &[4]float64{1, 2, 4, 3}},
		{ID: "p1", LabelID: "dent", Type: GeomPolygon, Polygons: [][][2]float64{{{1, 1}, {5, 1}, {5, 5}, {1, 5}}}},
		{ID: "m1", LabelID: "oil", Type: GeomMask, Mask: &MaskData{Encoding: "rle_counts", Size: [2]int{10, 10}, Runs: runs}},
	}, false, false)
	if err != nil {
		t.Fatalf("ValidateMarks failed: %v", err)
	}
	if marks[0].Area != 12 {
		t.Fatalf("bbox area = %v, want 12", marks[0].Area)
	}
	if marks[1].Area != 16 {
		t.Fatalf("polygon area = %v, want 16", marks[1].Area)
	}
	if marks[2].Mask.Encoding != "coco_rle" || marks[2].Area != 4 {
		t.Fatalf("mask normalized = %+v, area = %v", marks[2].Mask, marks[2].Area)
	}
	if *marks[2].BBox != [4]float64{2, 4, 2, 2} {
		t.Fatalf("mask bbox = %v, want [2 4 2 2]", *marks[2].BBox)
	}

	// Verify AI draft forces origin=ai_draft while human rejects ai_draft origin.
	aiMarks, err := ValidateMarks(spec, 10, 10, []Mark{
		{ID: "a1", LabelID: "scratch", Type: GeomBBox, BBox: &[4]float64{1, 1, 2, 2}, Origin: OriginHuman},
	}, false, true)
	if err != nil || aiMarks[0].Origin != OriginAIDraft {
		t.Fatalf("expected ai_draft origin, got %+v err=%v", aiMarks, err)
	}
	if _, err := ValidateMarks(spec, 10, 10, aiMarks, false, false); err == nil {
		t.Fatal("expected human validation to reject ai_draft origin")
	}

	// Verify COCO + PNG mask + review receipt export.
	exp, err := BuildExports("task-1", "ver-1", "user-a", "user-r", spec, []ExportItem{
		{Ordinal: 1, AssetFileID: "f1", RelativePath: "images/001.jpg", Width: 10, Height: 10, Marks: marks, ReviewedBy: "user-r", ReviewedAt: "2026-12-14T00:00:00Z"},
		{Ordinal: 2, AssetFileID: "f2", RelativePath: "images/002.jpg", Width: 10, Height: 10, IsNegative: true, ReviewedBy: "user-r", ReviewedAt: "2026-12-14T00:00:00Z"},
	})
	if err != nil {
		t.Fatalf("BuildExports failed: %v", err)
	}
	if exp.Summary.TotalImages != 2 || exp.Summary.NegativeImages != 1 || exp.Summary.TotalMarks != 3 || exp.Summary.TaskType != "segmentation" {
		t.Fatalf("unexpected export summary: %+v", exp.Summary)
	}
	var coco map[string]any
	if err := json.Unmarshal(exp.CocoJSON, &coco); err != nil {
		t.Fatalf("invalid coco JSON: %v", err)
	}
	pngBytes, ok := exp.MaskPNGs["annotations/masks/images/001_mask.png"]
	if !ok {
		t.Fatalf("expected mask PNG in exports, got keys %v", exp.MaskPNGs)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("invalid exported mask PNG: %v", err)
	}
	if img.Bounds().Dx() != 10 || img.Bounds().Dy() != 10 {
		t.Fatalf("mask PNG bounds = %v, want 10x10", img.Bounds())
	}
}
