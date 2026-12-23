package dataprocess

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/annotation"
)

func makeCheckerImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(40)
			if ((x/4)+(y/4))%2 == 0 {
				v = 210
			}
			img.SetNRGBA(x, y, color.NRGBA{R: v, G: uint8((x * 255) / max(1, w-1)), B: uint8((y * 255) / max(1, h-1)), A: 255})
		}
	}
	return img
}

func TestCocoSegmentationMarshalRoundTrip(t *testing.T) {
	doc := annotation.CocoDoc{
		Images:     []annotation.CocoImage{{ID: 1, FileName: "a.jpg", Width: 10, Height: 8}},
		Categories: []annotation.CocoCategory{{ID: 1, Name: "scratch"}},
		Annotations: []annotation.CocoAnnotation{
			{
				ID: 1, ImageID: 1, CategoryID: 1,
				BBox:         []float64{1, 2, 3, 4},
				Segmentation: annotation.CocoSegmentation{Kind: "polygon", Polygons: [][]float64{{1, 2, 4, 2, 4, 6, 1, 6}}},
			},
			{
				ID: 2, ImageID: 1, CategoryID: 1,
				BBox: []float64{0, 0, 2, 2},
				Segmentation: annotation.CocoSegmentation{
					Kind:      "rle_compressed",
					Size:      [2]int{8, 10},
					CountsStr: annotation.EncodeCocoRLE([]int{0, 2, 6, 2, 70}),
				},
			},
		},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal coco: %v", err)
	}
	parsed, err := annotation.ParseCocoDoc(raw)
	if err != nil {
		t.Fatalf("re-parse coco: %v\nraw=%s", err, string(raw))
	}
	if len(parsed.Annotations) != 2 {
		t.Fatalf("expected 2 annotations, got %d", len(parsed.Annotations))
	}
	if parsed.Annotations[0].Segmentation.Kind != "polygon" || len(parsed.Annotations[0].Segmentation.Polygons) != 1 {
		t.Fatalf("polygon roundtrip mismatch: %+v", parsed.Annotations[0].Segmentation)
	}
	if parsed.Annotations[1].Segmentation.Kind != "rle_compressed" || parsed.Annotations[1].Segmentation.CountsStr != doc.Annotations[1].Segmentation.CountsStr {
		t.Fatalf("rle roundtrip mismatch: %+v", parsed.Annotations[1].Segmentation)
	}
}

func TestOrthogonalTransformsAndAnnotationsLossless(t *testing.T) {
	// 12x8 asymmetric image with a single lit rectangle at bbox [2, 1, 4, 3].
	w, h := 12, 8
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	grid := make([]bool, w*h)
	for y := 1; y < 4; y++ {
		for x := 2; x < 6; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
			grid[y*w+x] = true
		}
	}
	rleStr := annotation.EncodeCocoRLE(BinaryGridToCocoRuns(grid, w, h))
	ann := annotation.CocoAnnotation{
		ID: 1, ImageID: 1, CategoryID: 1,
		BBox: []float64{2, 1, 4, 3},
		Segmentation: annotation.CocoSegmentation{
			Kind:      "rle_compressed",
			Size:      [2]int{h, w},
			CountsStr: rleStr,
		},
	}

	for _, op := range []AugmentOp{OpHorizontalFlip, OpVerticalFlip, OpRotate90, OpRotate180, OpRotate270} {
		steps := []AugmentStep{{Op: op}}
		tImg := ApplyAugmentSteps(src, steps)
		tAnn, err := TransformCocoAnnotation(ann, w, h, steps)
		if err != nil {
			t.Fatalf("op=%s transform ann failed: %v", op, err)
		}
		nw, nh := TransformDimensions(w, h, steps)
		if tImg.Rect.Dx() != nw || tImg.Rect.Dy() != nh {
			t.Fatalf("op=%s dim mismatch: img=(%d,%d) expected=(%d,%d)", op, tImg.Rect.Dx(), tImg.Rect.Dy(), nw, nh)
		}
		// Compute actual red-pixel bbox on transformed image and assert exact match.
		minX, minY, maxX, maxY := nw, nh, -1, -1
		for y := 0; y < nh; y++ {
			for x := 0; x < nw; x++ {
				if tImg.NRGBAAt(x, y).R == 255 {
					minX = min(minX, x)
					minY = min(minY, y)
					maxX = max(maxX, x)
					maxY = max(maxY, y)
				}
			}
		}
		got := tAnn.BBox
		want := []float64{float64(minX), float64(minY), float64(maxX - minX + 1), float64(maxY - minY + 1)}
		for i := range 4 {
			if math.Abs(got[i]-want[i]) > 0.01 {
				t.Fatalf("op=%s bbox mismatch: got=%v want=%v", op, got, want)
			}
		}
		// Verify RLE mask aligns pixel-for-pixel with the transformed image!
		mh, mw, runs, ok, err := annotation.DecodeMaskRuns(tAnn.Segmentation)
		if err != nil || !ok || mw != nw || mh != nh {
			t.Fatalf("op=%s bad transformed rle: ok=%v err=%v (%dx%d)", op, ok, err, mw, mh)
		}
		tGrid := annotation.MaskToBinaryGrid(mh, mw, runs)
		for y := 0; y < nh; y++ {
			for x := 0; x < nw; x++ {
				pixLit := tImg.NRGBAAt(x, y).R == 255
				if tGrid[y*nw+x] != pixLit {
					t.Fatalf("op=%s rle pixel mismatch at (%d,%d): mask=%v img=%v", op, x, y, tGrid[y*nw+x], pixLit)
				}
			}
		}
	}

	// 4x rotate90 is identity on polygons.
	polyAnn := annotation.CocoAnnotation{
		ID: 2, ImageID: 1, CategoryID: 1,
		BBox:         []float64{2, 1, 4, 3},
		Segmentation: annotation.CocoSegmentation{Kind: "polygon", Polygons: [][]float64{{2, 1, 6, 1, 6, 4, 2, 4}}},
	}
	rot4, err := TransformCocoAnnotation(polyAnn, w, h, []AugmentStep{
		{Op: OpRotate90}, {Op: OpRotate90}, {Op: OpRotate90}, {Op: OpRotate90},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range polyAnn.Segmentation.Polygons[0] {
		if rot4.Segmentation.Polygons[0][i] != polyAnn.Segmentation.Polygons[0][i] {
			t.Fatalf("4x rot90 polygon not identity: got=%v want=%v", rot4.Segmentation.Polygons[0], polyAnn.Segmentation.Polygons[0])
		}
	}

	// Grayscale PNG mask transform matches rotated dimensions.
	var maskBuf bytes.Buffer
	gMask := image.NewGray(image.Rect(0, 0, w, h))
	gMask.SetGray(2, 1, color.Gray{Y: 255})
	_ = png.Encode(&maskBuf, gMask)
	rotPNG, nw, nh, err := TransformGrayMaskPNG(maskBuf.Bytes(), []AugmentStep{{Op: OpRotate90}})
	if err != nil || nw != h || nh != w {
		t.Fatalf("mask png rot90 failed: nw=%d nh=%d err=%v", nw, nh, err)
	}
	dec, _ := png.Decode(bytes.NewReader(rotPNG))
	r, _, _, _ := dec.At(h-1-1, 2).RGBA()
	if r == 0 {
		t.Fatalf("expected rotated mask pixel at (%d,%d) to be lit", h-2, 2)
	}
}

func TestAugmentPlanningAndGuardrails(t *testing.T) {
	// Rejects multiplier > 10.
	if _, err := NormalizeAugmentParams(AugmentParams{Multiplier: 12, IncludeOriginals: true}, 10); err == nil {
		t.Fatal("expected error for multiplier > 10")
	}
	// Rejects discrete-only ops requesting 4x with only 2 geometric ops.
	if _, err := NormalizeAugmentParams(AugmentParams{
		Multiplier:       4,
		IncludeOriginals: true,
		Ops:              []AugmentOp{OpHorizontalFlip, OpVerticalFlip},
	}, 10); err == nil {
		t.Fatal("expected error when discrete geometric ops cannot support 4x unique expansion")
	}
	// Rejects exceeding MaxOutputImages.
	if _, err := NormalizeAugmentParams(AugmentParams{Multiplier: 5, IncludeOriginals: true}, 5000); err == nil {
		t.Fatal("expected error when output exceeds 20,000 images")
	}
	// 3x expansion of 10 images with include_originals=true produces exactly 20 variants (10+20=30).
	p, err := NormalizeAugmentParams(AugmentParams{
		Multiplier:       3.0,
		IncludeOriginals: true,
		Ops:              DefaultAugmentOps,
		Seed:             123,
	}, 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	hashes := make([]string, 10)
	for i := range hashes {
		hashes[i] = string(rune('a' + i))
	}
	plan := PlanAugmentations(p, hashes)
	if len(plan) != 20 {
		t.Fatalf("expected 20 extra variants for 3x of 10 images, got %d", len(plan))
	}
	// Photometric brightness/contrast/gamma run cleanly without panic.
	src := makeCheckerImage(32, 24)
	aug := ApplyAugmentSteps(src, []AugmentStep{
		{Op: OpBrightness, Factor: 1.2},
		{Op: OpContrast, Factor: 1.15},
		{Op: OpGamma, Factor: 0.85},
	})
	if aug.Rect.Dx() != 32 || aug.Rect.Dy() != 24 {
		t.Fatalf("unexpected photometric output size: %v", aug.Rect)
	}
}

func TestInspectImageAndNearDedup(t *testing.T) {
	// Corrupt bytes detected.
	bad := InspectImageBytes([]byte("not an image"))
	if !bad.Corrupt {
		t.Fatal("expected corrupt=true for invalid bytes")
	}
	// Sharp checkerboard vs flat gray blur comparison.
	sharp := makeCheckerImage(64, 64)
	flat := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			flat.SetNRGBA(x, y, color.NRGBA{R: 120, G: 120, B: 120, A: 255})
		}
	}
	var b1, b2, b3 bytes.Buffer
	_ = jpeg.Encode(&b1, sharp, &jpeg.Options{Quality: 95})
	_ = jpeg.Encode(&b2, sharp, &jpeg.Options{Quality: 80}) // near-duplicate of sharp
	_ = png.Encode(&b3, flat)

	m1 := InspectImageBytes(b1.Bytes())
	m2 := InspectImageBytes(b2.Bytes())
	m3 := InspectImageBytes(b3.Bytes())
	if m1.BlurVariance <= m3.BlurVariance {
		t.Fatalf("expected sharp blur variance (%v) > flat (%v)", m1.BlurVariance, m3.BlurVariance)
	}
	if dist := HammingDistance64(m1.DHash, m2.DHash); dist > 2 {
		t.Fatalf("expected recompressed image to have tiny dHash distance, got %d", dist)
	}
	clusters := ClusterNearDuplicates([]uint64{m1.DHash, m2.DHash, ^m1.DHash}, 4)
	if len(clusters) != 1 || len(clusters[0]) != 2 || clusters[0][0] != 0 || clusters[0][1] != 1 {
		t.Fatalf("unexpected near-dup clusters: %+v", clusters)
	}
}

func TestPlanDatasetMerge(t *testing.T) {
	s1 := MergeSourceDataset{
		AssetID: "a1", VersionID: "v1", Alias: "batch1",
		Images: []MergeSourceImage{
			{FileID: "f1", RelativePath: "img1.jpg", SHA256: "sha_same", Width: 100, Height: 80},
			{FileID: "f2", RelativePath: "img2.jpg", SHA256: "sha_2", Width: 100, Height: 80},
		},
		Coco: &annotation.CocoDoc{
			Images:      []annotation.CocoImage{{ID: 1, FileName: "img1.jpg", Width: 100, Height: 80}, {ID: 2, FileName: "img2.jpg", Width: 100, Height: 80}},
			Categories:  []annotation.CocoCategory{{ID: 1, Name: "Copper"}},
			Annotations: []annotation.CocoAnnotation{{ID: 1, ImageID: 1, CategoryID: 1, BBox: []float64{1, 1, 10, 10}}},
		},
	}
	s2 := MergeSourceDataset{
		AssetID: "a2", VersionID: "v2", Alias: "batch2",
		Images: []MergeSourceImage{
			{FileID: "f3", RelativePath: "dup.jpg", SHA256: "sha_same", Width: 100, Height: 80},
			{FileID: "f4", RelativePath: "img2.jpg", SHA256: "sha_4", Width: 100, Height: 80},
		},
		Coco: &annotation.CocoDoc{
			Images:      []annotation.CocoImage{{ID: 1, FileName: "dup.jpg", Width: 100, Height: 80}, {ID: 2, FileName: "img2.jpg", Width: 100, Height: 80}},
			Categories:  []annotation.CocoCategory{{ID: 5, Name: "copper_alias"}},
			Annotations: []annotation.CocoAnnotation{{ID: 9, ImageID: 2, CategoryID: 5, BBox: []float64{5, 5, 12, 12}}},
		},
	}

	plan, err := PlanDatasetMerge([]MergeSourceDataset{s1, s2}, MergeOptions{
		DedupBySHA256:        true,
		PathConflictStrategy: PathConflictPrefix,
		LabelMergeStrategy:   LabelMergeMapping,
		LabelMapping:         map[string]string{"copper_alias": "Copper"},
	})
	if err != nil {
		t.Fatalf("merge failed: %v", err)
	}
	if plan.OutputImages != 3 || plan.DedupedImages != 1 {
		t.Fatalf("expected 3 output / 1 deduped, got %d / %d", plan.OutputImages, plan.DedupedImages)
	}
	if len(plan.MergedCategories) != 1 || plan.MergedCategories[0] != "Copper" {
		t.Fatalf("expected unified single category Copper, got %v", plan.MergedCategories)
	}
	if plan.TotalAnnotations != 2 {
		t.Fatalf("expected 2 merged annotations, got %d", plan.TotalAnnotations)
	}
	if plan.Images[1].FinalPath == plan.Images[2].FinalPath {
		t.Fatalf("path conflict was not resolved: %+v", plan.Images)
	}
}

func TestResolveSafeLocalPathGuardsEscape(t *testing.T) {
	tmp := t.TempDir()
	allowed := filepath.Join(tmp, "allowed")
	outside := filepath.Join(tmp, "outside")
	_ = os.MkdirAll(allowed, 0o755)
	_ = os.MkdirAll(outside, 0o755)
	_ = os.WriteFile(filepath.Join(allowed, "clip.mp4"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(outside, "secret.mp4"), []byte("secret"), 0o644)
	_ = os.Symlink(filepath.Join(outside, "secret.mp4"), filepath.Join(allowed, "escape.mp4"))

	roots := ParseLocalRoots(allowed)
	if len(roots) != 1 {
		t.Fatalf("expected 1 parsed root, got %v", roots)
	}
	if _, _, err := ResolveSafeLocalPath(roots, 0, "clip.mp4"); err != nil {
		t.Fatalf("expected valid local file to pass: %v", err)
	}
	if _, _, err := ResolveSafeLocalPath(roots, 0, "../outside/secret.mp4"); err == nil {
		t.Fatal("expected .. traversal to be rejected")
	}
	if _, _, err := ResolveSafeLocalPath(roots, 0, "escape.mp4"); err == nil {
		t.Fatal("expected symlink escape outside root to be rejected")
	}
	entries, err := ListLocalEntries(roots, 0, "")
	if err != nil {
		t.Fatalf("list local entries failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "clip.mp4" {
		t.Fatalf("expected only clip.mp4 (symlink filtered out), got %+v", entries)
	}
}

func TestSelectMatchingModels(t *testing.T) {
	spec := annotation.SpecPayload{
		GeometryTypes: []string{"bbox"},
		Labels: []annotation.LabelDefinition{
			{ID: "copper", Name: "露铜"},
			{ID: "stain", Name: "脏污"},
		},
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	candidates := []ModelCandidate{
		{
			AssetID: "m1", AssetName: "SupersetHighScore", VersionID: "v1",
			TaskType: "object_detection", Classes: []string{"露铜", "脏污", "划痕"},
			HasWeights: true, PublishedAt: t0,
			EvalMetrics: map[string]float64{"mAP50_95": 0.91},
		},
		{
			AssetID: "m2", AssetName: "ExactOlder", VersionID: "v2",
			TaskType: "object_detection", Classes: []string{"copper", "stain"},
			HasWeights: true, PublishedAt: t0,
			EvalMetrics: map[string]float64{"mAP50_95": 0.72},
		},
		{
			AssetID: "m3", AssetName: "ExactBest", VersionID: "v3",
			TaskType: "object_detection", Classes: []string{"露铜", "脏污"},
			HasWeights: true, PublishedAt: t0.Add(time.Hour),
			EvalMetrics: map[string]float64{"mAP50_95": 0.84},
		},
		{
			AssetID: "m4", AssetName: "MissingWeights", VersionID: "v4",
			TaskType: "object_detection", Classes: []string{"露铜", "脏污"},
			HasWeights: false, PublishedAt: t0.Add(2 * time.Hour),
			EvalMetrics: map[string]float64{"mAP50_95": 0.99},
		},
		{
			AssetID: "m5", AssetName: "PartialOnly", VersionID: "v5",
			TaskType: "object_detection", Classes: []string{"露铜"},
			HasWeights: true, PublishedAt: t0,
			EvalMetrics: map[string]float64{"mAP50_95": 0.95},
		},
	}

	// Best matching prefers exact label match (m3: 0.84) over superset (m1: 0.91) and rejects missing weights & partial.
	rep := SelectMatchingModels(spec, candidates, ModelMatchOptions{
		SelectionMode: ModelSelectionBestMatching,
		AllowSuperset: true,
	})
	if rep.Selected == nil || rep.Selected.Candidate.AssetID != "m3" {
		t.Fatalf("expected m3 as best exact match, got %+v", rep.Selected)
	}
	if rep.RejectedCount != 2 {
		t.Fatalf("expected 2 rejected (m4 missing weights, m5 partial), got %d", rep.RejectedCount)
	}

	// Explicit selection picks m1 and ignores extra class "划痕".
	exp := SelectMatchingModels(spec, candidates, ModelMatchOptions{
		SelectionMode: ModelSelectionExplicit,
		ModelAssetID:  "m1",
		// A rejected candidate outside the explicit identity must not enter
		// the report or affect the rejection count.
	})
	if exp.Selected == nil || exp.Selected.Candidate.AssetID != "m1" || len(exp.Selected.IgnoredClasses) != 1 {
		t.Fatalf("unexpected explicit selection: %+v", exp.Selected)
	}
	expWithUnrelatedRejected := SelectMatchingModels(spec, append(candidates, ModelCandidate{AssetID: "other", VersionID: "other-v", ReviewStatus: "rejected", HasWeights: true}), ModelMatchOptions{SelectionMode: ModelSelectionExplicit, ModelAssetID: "m1"})
	if expWithUnrelatedRejected.RejectedCount != 0 || len(expWithUnrelatedRejected.Candidates) != 1 {
		t.Fatalf("unrelated rejected candidate leaked into explicit selection: %+v", expWithUnrelatedRejected)
	}
}

func TestSelectMatchingModelsRejectsRejectedCandidate(t *testing.T) {
	spec := annotation.SpecPayload{GeometryTypes: []string{"bbox"}, Labels: []annotation.LabelDefinition{{ID: "c", Name: "class"}}}
	report := SelectMatchingModels(spec, []ModelCandidate{{AssetID: "rejected", ReviewStatus: "rejected", TaskType: "object_detection", Classes: []string{"class"}, HasWeights: true}}, ModelMatchOptions{})
	if report.Selected != nil || report.RejectedCount != 1 || len(report.Candidates) != 1 {
		t.Fatalf("rejected candidate was selected: %+v", report)
	}
}
