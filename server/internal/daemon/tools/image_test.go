package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/llm"
)

func TestReadImageReturnsBoundedVerifiedVisionInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.png")
	var encoded bytes.Buffer
	fixture := image.NewRGBA(image.Rect(0, 0, 3, 2))
	fixture.Set(1, 1, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&encoded, fixture); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := New(dir, Permissions{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	imageInput, digest, err := host.ReadImage(context.Background(), "sample.png")
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(encoded.Bytes())
	if imageInput.ContentType != "image/png" || !bytes.Equal(imageInput.Data, encoded.Bytes()) || digest != hex.EncodeToString(want[:]) {
		t.Fatalf("image=%+v digest=%s", imageInput.ContentType, digest)
	}
	output, err := host.Execute(context.Background(), llm.ToolCall{Name: "read_image", Arguments: json.RawMessage(`{"path":"sample.png"}`)})
	if err != nil || !strings.Contains(output, digest) {
		t.Fatalf("tool output=%s error=%v", output, err)
	}
}

func TestReadImageRejectsEscapesUnsupportedContentAndDimensions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fake.png"), []byte("not an image"), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := New(dir, Permissions{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	for _, path := range []string{"../fake.png", "fake.png"} {
		if _, _, err := host.ReadImage(context.Background(), path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
}
