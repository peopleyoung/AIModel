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
	if _, ok := parsed["path"]; ok {
		t.Fatalf("default path should be omitted, got %v", parsed["path"])
	}
}

func TestWriteYOLOSplitDataYAMLPathPolicy(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		wantPath  string
		wantError bool
	}{
		{name: "empty path"},
		{name: "whitespace path", path: " \t\n"},
		{name: "dot path", path: "."},
		{name: "trimmed dot path", path: " . \t"},
		{name: "explicit relative directory", path: "subset", wantPath: "subset"},
		{name: "absolute path", path: "/datasets", wantError: true},
		{name: "backslash path", path: `subset\images`, wantError: true},
		{name: "NUL path", path: "subset\x00images", wantError: true},
		{name: "parent traversal", path: "subset/../datasets", wantError: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			err := WriteYOLOSplitDataYAML(&output, []CocoCategory{{Name: "car"}}, YOLOSplitDataYAMLInput{
				Path: test.path, Train: "images/train", Val: "images/val",
			})
			if (err != nil) != test.wantError {
				t.Fatalf("WriteYOLOSplitDataYAML() error = %v, wantError %t", err, test.wantError)
			}
			if test.wantError {
				return
			}

			var parsed map[string]any
			if err := yaml.Unmarshal(output.Bytes(), &parsed); err != nil {
				t.Fatal(err)
			}
			gotPath, hasPath := parsed["path"]
			if test.wantPath == "" {
				if hasPath {
					t.Fatalf("default path should be omitted, got %v", gotPath)
				}
				return
			}
			if !hasPath || gotPath != test.wantPath {
				t.Fatalf("path = %v, present %t, want %q", gotPath, hasPath, test.wantPath)
			}
		})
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
