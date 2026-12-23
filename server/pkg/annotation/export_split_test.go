package annotation

import (
	"bytes"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWriteYOLOSplitDataYAMLUsesExplicitPaths(t *testing.T) {
	var output bytes.Buffer
	err := WriteYOLOSplitDataYAML(&output, []CocoCategory{{Name: "car"}}, YOLOSplitDataYAMLInput{Train: "images/train", Val: "images/val", Test: "images/test", Manifest: "split_manifest.json"})
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(output.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"train": "images/train", "val": "images/val", "test": "images/test", "split_manifest": "split_manifest.json"} {
		if parsed[key] != want {
			t.Fatalf("%s = %v, want %s", key, parsed[key], want)
		}
	}
}

func TestPolygonToRLEHonorsImageDimensions(t *testing.T) {
	mask, err := PolygonToRLE([][][2]float64{{{1, 1}, {4, 1}, {4, 4}, {1, 4}}}, 6, 6)
	if err != nil {
		t.Fatal(err)
	}
	if mask.Size != [2]int{6, 6} || len(mask.Runs) == 0 {
		t.Fatalf("unexpected polygon mask: %+v", mask)
	}
	if _, err := ValidateMarks(SpecPayload{Labels: []LabelDefinition{{ID: "x", Name: "X", Color: "#ffffff"}}, GeometryTypes: []string{GeomMask}}, 6, 6, []Mark{{ID: "m", LabelID: "x", Type: GeomMask, Mask: &mask}}, false, true); err != nil {
		t.Fatal(err)
	}
}
