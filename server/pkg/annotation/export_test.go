package annotation

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func gridToRuns(grid []bool, width, height int) []int {
	// COCO RLE is column-major starting with background (0) run.
	var runs []int
	curVal := false
	curLen := 0
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			v := grid[y*width+x]
			if v == curVal {
				curLen++
			} else {
				runs = append(runs, curLen)
				curVal = v
				curLen = 1
			}
		}
	}
	runs = append(runs, curLen)
	return runs
}

func makeRectGrid(width, height, x0, y0, x1, y1 int) []bool {
	grid := make([]bool, width*height)
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			if x >= 0 && x < width && y >= 0 && y < height {
				grid[y*width+x] = true
			}
		}
	}
	return grid
}

func TestCheckStemConflicts(t *testing.T) {
	doc := CocoDoc{
		Images: []CocoImage{
			{ID: 1, FileName: "batch1/sample.jpg", Width: 100, Height: 100},
			{ID: 2, FileName: "batch1/sample.png", Width: 100, Height: 100},
			{ID: 3, FileName: "batch2/sample.jpg", Width: 100, Height: 100},
			{ID: 4, FileName: "unique.webp", Width: 100, Height: 100},
		},
	}
	conflicts := CheckStemConflicts(doc)
	if len(conflicts) != 1 {
		t.Fatalf("got %d conflicts, want 1: %+v", len(conflicts), conflicts)
	}
	if conflicts[0].Stem != "batch1/sample" || len(conflicts[0].Paths) != 2 ||
		conflicts[0].Paths[0] != "batch1/sample.jpg" || conflicts[0].Paths[1] != "batch1/sample.png" {
		t.Fatalf("unexpected conflict: %+v", conflicts[0])
	}
}

func TestWriteVOCAnnotationXMLGolden(t *testing.T) {
	img := CocoImage{ID: 1, FileName: "lotA/cam1/frame_01.jpg", Width: 100, Height: 80}
	cats := map[int]string{
		1: "scratch & dent <A>",
		2: "stain",
	}
	anns := []CocoAnnotation{
		// Normal bbox at [0, 0, 10, 20] -> 1-based [1, 1, 10, 20]
		{ID: 1, ImageID: 1, CategoryID: 1, BBox: []float64{0, 0, 10, 20}},
		// Out-of-bounds bbox clamped to [1..100, 1..80]
		{ID: 2, ImageID: 1, CategoryID: 2, BBox: []float64{-3.2, 75.4, 20, 15}},
		// Polygon without explicit bbox -> computed from polygon vertices [10..30, 15..35]
		{
			ID: 3, ImageID: 1, CategoryID: 2,
			Segmentation: CocoSegmentation{
				Kind:     "polygon",
				Polygons: [][]float64{{10, 15, 30, 15, 30, 35, 10, 35}},
			},
		},
	}

	var buf bytes.Buffer
	if err := WriteVOCAnnotationXML(&buf, img, anns, cats); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	want := `<?xml version="1.0" encoding="UTF-8"?>
<annotation>
  <folder>lotA/cam1</folder>
  <filename>frame_01.jpg</filename>
  <path>lotA/cam1/frame_01.jpg</path>
  <source>
    <database>Multica</database>
  </source>
  <size>
    <width>100</width>
    <height>80</height>
    <depth>3</depth>
  </size>
  <segmented>0</segmented>
  <object>
    <name>scratch &amp; dent &lt;A&gt;</name>
    <pose>Unspecified</pose>
    <truncated>0</truncated>
    <difficult>0</difficult>
    <bndbox>
      <xmin>1</xmin>
      <ymin>1</ymin>
      <xmax>10</xmax>
      <ymax>20</ymax>
    </bndbox>
  </object>
  <object>
    <name>stain</name>
    <pose>Unspecified</pose>
    <truncated>0</truncated>
    <difficult>0</difficult>
    <bndbox>
      <xmin>1</xmin>
      <ymin>76</ymin>
      <xmax>17</xmax>
      <ymax>80</ymax>
    </bndbox>
  </object>
  <object>
    <name>stain</name>
    <pose>Unspecified</pose>
    <truncated>0</truncated>
    <difficult>0</difficult>
    <bndbox>
      <xmin>11</xmin>
      <ymin>16</ymin>
      <xmax>30</xmax>
      <ymax>35</ymax>
    </bndbox>
  </object>
</annotation>
`
	if got != want {
		t.Fatalf("VOC XML mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// Negative image emits valid XML with zero <object> elements.
	buf.Reset()
	negImg := CocoImage{ID: 2, FileName: "clean.png", Width: 64, Height: 64}
	if err := WriteVOCAnnotationXML(&buf, negImg, nil, cats); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "<object>") || !strings.Contains(buf.String(), "<segmented>0</segmented>") {
		t.Fatalf("unexpected negative VOC xml:\n%s", buf.String())
	}
}

func TestWriteYOLODetectionAndDataYAMLGolden(t *testing.T) {
	img := CocoImage{ID: 1, FileName: "a.jpg", Width: 200, Height: 100}
	catIdx := map[int]int{1: 0, 2: 1}
	anns := []CocoAnnotation{
		{ID: 1, ImageID: 1, CategoryID: 1, BBox: []float64{20, 10, 40, 20}},
		{ID: 2, ImageID: 1, CategoryID: 2, BBox: []float64{-10, 90, 30, 30}},
	}
	var buf bytes.Buffer
	if err := WriteYOLODetectionLabel(&buf, img, anns, catIdx); err != nil {
		t.Fatal(err)
	}
	want := "0 0.200000 0.200000 0.200000 0.200000\n1 0.050000 0.950000 0.100000 0.100000\n"
	if buf.String() != want {
		t.Fatalf("YOLO detection mismatch:\ngot:\n%q\nwant:\n%q", buf.String(), want)
	}

	// Negative sample produces empty label file.
	buf.Reset()
	if err := WriteYOLODetectionLabel(&buf, img, nil, catIdx); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected empty YOLO txt for negative sample, got %q", buf.String())
	}

	// data.yaml with special characters in class names must round-trip cleanly.
	cats := []CocoCategory{
		{ID: 1, Name: "露铜: high-risk"},
		{ID: 2, Name: `stain "oil" #1`},
		{ID: 3, Name: "true"},
	}
	buf.Reset()
	if err := WriteYOLODataYAML(&buf, cats); err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Path  string         `yaml:"path"`
		Train string         `yaml:"train"`
		Val   string         `yaml:"val"`
		NC    int            `yaml:"nc"`
		Names map[int]string `yaml:"names"`
	}
	if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("yaml round-trip parse failed: %v\nraw:\n%s", err, buf.String())
	}
	if parsed.Path != "." || parsed.Train != "images" || parsed.Val != "images" || parsed.NC != 3 {
		t.Fatalf("unexpected data.yaml header: %+v", parsed)
	}
	if parsed.Names[0] != "露铜: high-risk" || parsed.Names[1] != `stain "oil" #1` || parsed.Names[2] != "true" {
		t.Fatalf("unexpected data.yaml names: %+v", parsed.Names)
	}
}

func TestContourExtractionEdgeCases(t *testing.T) {
	t.Run("solid_block_compressed_rle", func(t *testing.T) {
		w, h := 64, 48
		grid := makeRectGrid(w, h, 10, 8, 30, 28)
		runs := gridToRuns(grid, w, h)
		encoded := EncodeCocoRLE(runs)

		// Verify compressed RLE round-trip matches original binary grid bit-for-bit.
		decoded, err := DecodeCocoRLE(encoded)
		if err != nil {
			t.Fatal(err)
		}
		roundTrip := MaskToBinaryGrid(h, w, decoded)
		for i := range grid {
			if grid[i] != roundTrip[i] {
				t.Fatalf("RLE round-trip mismatch at pixel %d", i)
			}
		}

		contours, hasHoles := ExtractMaskContours(roundTrip, w, h)
		if hasHoles {
			t.Fatal("solid block should not report holes")
		}
		if len(contours) != 1 {
			t.Fatalf("got %d contours, want 1", len(contours))
		}
		if len(contours[0]) != 4 {
			t.Fatalf("simplified solid rectangle should have 4 corners, got %d: %v", len(contours[0]), contours[0])
		}
	})

	t.Run("mask_with_hole_reports_warning", func(t *testing.T) {
		w, h := 40, 40
		grid := makeRectGrid(w, h, 5, 5, 34, 34)
		// Punch a 10x10 interior hole.
		for y := 15; y <= 24; y++ {
			for x := 15; x <= 24; x++ {
				grid[y*w+x] = false
			}
		}
		contours, hasHoles := ExtractMaskContours(grid, w, h)
		if !hasHoles {
			t.Fatal("expected hasHoles=true for donut mask")
		}
		if len(contours) != 1 || len(contours[0]) < 4 {
			t.Fatalf("expected 1 outer contour with >=4 pts, got %v", contours)
		}
	})

	t.Run("multi_component_bridges_into_single_ring", func(t *testing.T) {
		w, h := 50, 30
		grid := makeRectGrid(w, h, 2, 4, 12, 16)
		for y := 8; y <= 22; y++ {
			for x := 30; x <= 44; x++ {
				grid[y*w+x] = true
			}
		}
		contours, hasHoles := ExtractMaskContours(grid, w, h)
		if hasHoles {
			t.Fatal("disjoint solid rectangles should not report holes")
		}
		if len(contours) != 2 {
			t.Fatalf("got %d components, want 2", len(contours))
		}
		merged := MergeMultiSegment(contours)
		// 4 + 4 + 2 bridge vertices = 10 points.
		if len(merged) != 10 {
			t.Fatalf("merged multi-component contour has %d pts, want 10: %v", len(merged), merged)
		}
	})

	t.Run("tiny_single_pixel_discarded", func(t *testing.T) {
		w, h := 20, 20
		grid := make([]bool, w*h)
		grid[5*w+5] = true
		grid[10*w+10] = true
		grid[10*w+11] = true
		grid[11*w+10] = true // 3 pixels (< MinContourArea=4)
		contours, _ := ExtractMaskContours(grid, w, h)
		if len(contours) != 0 {
			t.Fatalf("components <4px should be discarded, got %v", contours)
		}
	})

	t.Run("diagonally_touching_squares", func(t *testing.T) {
		w, h := 30, 30
		grid := makeRectGrid(w, h, 4, 4, 10, 10)
		for y := 11; y <= 17; y++ {
			for x := 11; x <= 17; x++ {
				grid[y*w+x] = true
			}
		}
		contours, hasHoles := ExtractMaskContours(grid, w, h)
		if hasHoles {
			t.Fatal("diagonally touching solid squares should not report holes")
		}
		// 8-connected: forms 1 single connected component traced cleanly without looping.
		if len(contours) != 1 || len(contours[0]) < 6 {
			t.Fatalf("expected 1 traced contour enclosing both squares, got %v", contours)
		}
	})

	t.Run("touches_all_four_image_edges", func(t *testing.T) {
		w, h := 20, 16
		grid := makeRectGrid(w, h, 0, 0, w-1, h-1)
		contours, hasHoles := ExtractMaskContours(grid, w, h)
		if hasHoles {
			t.Fatal("full-image solid mask should not report holes")
		}
		if len(contours) != 1 || len(contours[0]) != 4 {
			t.Fatalf("full-image mask should yield 4 corners, got %v", contours)
		}
	})
}

func TestWriteYOLOSegLabelAllGeometriesAndDeterminism(t *testing.T) {
	w, h := 100, 100
	img := CocoImage{ID: 1, FileName: "seg.jpg", Width: w, Height: h}
	catIdx := map[int]int{1: 0, 2: 1}

	// Donut mask (uncompressed RLE counts) -> emits hole warning.
	donut := makeRectGrid(w, h, 10, 10, 40, 40)
	for y := 20; y <= 30; y++ {
		for x := 20; x <= 30; x++ {
			donut[y*w+x] = false
		}
	}
	donutRuns := gridToRuns(donut, w, h)

	// Degenerate 1-pixel mask (compressed RLE) -> falls back to bbox + emits warning.
	tiny := make([]bool, w*h)
	tiny[50*w+50] = true
	tinyRLE := EncodeCocoRLE(gridToRuns(tiny, w, h))

	anns := []CocoAnnotation{
		// 1. BBox -> 4 corners.
		{ID: 10, ImageID: 1, CategoryID: 1, BBox: []float64{10, 20, 30, 40}},
		// 2. Multi-segment polygon -> bridged into 1 line.
		{
			ID: 11, ImageID: 1, CategoryID: 2,
			Segmentation: CocoSegmentation{
				Kind: "polygon",
				Polygons: [][]float64{
					{0, 0, 10, 0, 10, 10, 0, 10},
					{20, 0, 30, 0, 30, 10, 20, 10},
				},
			},
		},
		// 3. Uncompressed RLE mask with hole.
		{
			ID: 12, ImageID: 1, CategoryID: 1,
			BBox: []float64{10, 10, 31, 31},
			Segmentation: CocoSegmentation{
				Kind:       "rle_counts",
				Size:       [2]int{h, w},
				CountsRuns: donutRuns,
			},
		},
		// 4. Degenerate compressed RLE mask -> fallback to bbox.
		{
			ID: 13, ImageID: 1, CategoryID: 2,
			BBox: []float64{50, 50, 1, 1},
			Segmentation: CocoSegmentation{
				Kind:      "rle_compressed",
				Size:      [2]int{h, w},
				CountsStr: tinyRLE,
			},
		},
	}

	var buf1, buf2 bytes.Buffer
	w1, err := WriteYOLOSegLabel(&buf1, img, anns, catIdx, nil)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := WriteYOLOSegLabel(&buf2, img, anns, catIdx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if buf1.String() != buf2.String() {
		t.Fatal("YOLO-seg output is not deterministic")
	}
	if len(w1) != 2 || len(w2) != 2 {
		t.Fatalf("expected 2 warnings (hole + degenerate), got %+v", w1)
	}
	if w1[0].AnnotationID != 12 || w1[0].Code != "mask_holes_omitted" {
		t.Fatalf("unexpected warning[0]: %+v", w1[0])
	}
	if w1[1].AnnotationID != 13 || w1[1].Code != "degenerate_mask_fallback_bbox" {
		t.Fatalf("unexpected warning[1]: %+v", w1[1])
	}

	lines := strings.Split(strings.TrimSpace(buf1.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 YOLO-seg lines, got %d:\n%s", len(lines), buf1.String())
	}
	wantBBoxLine := "0 0.100000 0.200000 0.400000 0.200000 0.400000 0.600000 0.100000 0.600000"
	if lines[0] != wantBBoxLine {
		t.Fatalf("bbox YOLO-seg line:\ngot:  %s\nwant: %s", lines[0], wantBBoxLine)
	}
	// Multi-segment polygon has 4+4+2 = 10 vertices -> 1 class + 20 coords = 21 tokens.
	if toks := strings.Fields(lines[1]); len(toks) != 21 || toks[0] != "1" {
		t.Fatalf("multi-segment polygon line unexpected token count %d: %s", len(toks), lines[1])
	}
	// Degenerate fallback bbox: [50,50,1,1] -> 4 corners.
	wantFallbackLine := "1 0.500000 0.500000 0.510000 0.500000 0.510000 0.510000 0.500000 0.510000"
	if lines[3] != wantFallbackLine {
		t.Fatalf("fallback YOLO-seg line:\ngot:  %s\nwant: %s", lines[3], wantFallbackLine)
	}
}

func TestParseCocoDocSegmentationVariants(t *testing.T) {
	// Verify JSON unmarshaling of empty [], polygon [[...]], compressed RLE, uncompressed RLE, and png_ref.
	grid := makeRectGrid(8, 8, 2, 2, 5, 5)
	runs := gridToRuns(grid, 8, 8)
	rawDoc := map[string]any{
		"info":   map[string]any{"version": "v1"},
		"images": []any{map[string]any{"id": 1, "file_name": "a.jpg", "width": 8, "height": 8}},
		"categories": []any{
			map[string]any{"id": 1, "name": "defect"},
		},
		"annotations": []any{
			map[string]any{"id": 1, "image_id": 1, "category_id": 1, "bbox": []float64{1, 1, 2, 2}, "segmentation": []any{}},
			map[string]any{"id": 2, "image_id": 1, "category_id": 1, "segmentation": [][]float64{{1, 1, 5, 1, 5, 5}}},
			map[string]any{"id": 3, "image_id": 1, "category_id": 1, "segmentation": map[string]any{"size": []int{8, 8}, "counts": EncodeCocoRLE(runs)}},
			map[string]any{"id": 4, "image_id": 1, "category_id": 1, "segmentation": map[string]any{"size": []int{8, 8}, "counts": runs}},
			map[string]any{"id": 5, "image_id": 1, "category_id": 1, "segmentation": map[string]any{"size": []int{8, 8}, "object_key": "assets/ws/a/v/mask.png", "sha256": strings.Repeat("a", 64)}},
		},
	}
	b, err := json.Marshal(rawDoc)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseCocoDoc(b)
	if err != nil {
		t.Fatal(err)
	}
	wantKinds := []string{"", "polygon", "rle_compressed", "rle_counts", "png_ref"}
	for i, want := range wantKinds {
		if got := doc.Annotations[i].Segmentation.Kind; got != want {
			t.Fatalf("ann[%d] segmentation kind = %q, want %q", i, got, want)
		}
	}
	if !CocoHasSegmentation(doc) {
		t.Fatal("expected CocoHasSegmentation=true")
	}
}
