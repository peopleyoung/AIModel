package assetimport

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 200, G: 50, B: 50, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInspectAndExtractZip35IndustrialImages(t *testing.T) {
	files := map[string][]byte{
		"__MACOSX/._001.jpg": []byte("junk"),
		"notes.txt":          []byte("ignore me"),
	}
	imgBytes := makeTestJPEG(t, 64, 48)
	for i := 1; i <= 35; i++ {
		files[fmt.Sprintf("135/part_%03d.jpg", i)] = imgBytes
	}
	archive := buildTestZip(t, files)

	inspection, err := InspectZip(bytes.NewReader(archive), int64(len(archive)), 10<<20, "images")
	if err != nil {
		t.Fatalf("InspectZip failed: %v", err)
	}
	if len(inspection.Images) != 35 {
		t.Fatalf("got %d images, want 35", len(inspection.Images))
	}
	if len(inspection.Skipped) != 2 {
		t.Fatalf("got %d skipped, want 2", len(inspection.Skipped))
	}
	if inspection.Images[0].Width != 64 || inspection.Images[0].Height != 48 || inspection.Images[0].ContentType != "image/jpeg" {
		t.Fatalf("unexpected image entry: %+v", inspection.Images[0])
	}
	if inspection.Images[0].RelativePath != "images/135/part_001.jpg" {
		t.Fatalf("unexpected relative path: %s", inspection.Images[0].RelativePath)
	}

	extracted := 0
	if _, err := ExtractZipImages(bytes.NewReader(archive), int64(len(archive)), 10<<20, "images", func(e ZipImageEntry, b []byte) error {
		if int64(len(b)) != e.SizeBytes {
			t.Fatalf("size mismatch for %s", e.RelativePath)
		}
		extracted++
		return nil
	}); err != nil {
		t.Fatalf("ExtractZipImages failed: %v", err)
	}
	if extracted != 35 {
		t.Fatalf("extracted %d, want 35", extracted)
	}
}

func TestInspectZipRejectsPathTraversal(t *testing.T) {
	archive := buildTestZip(t, map[string][]byte{
		"../evil.jpg": makeTestJPEG(t, 8, 8),
	})
	if _, err := InspectZip(bytes.NewReader(archive), int64(len(archive)), 10<<20, ""); err == nil {
		t.Fatal("expected path traversal zip to be rejected")
	}
}
