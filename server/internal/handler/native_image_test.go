package handler

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestPrepareNativeAttachmentImagePreservesAlphaAndAspectRatio(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 3072, 1024))
	source.SetNRGBA(1536, 512, color.NRGBA{R: 255, A: 128})
	var data bytes.Buffer
	if err := png.Encode(&data, source); err != nil {
		t.Fatal(err)
	}
	result, err := prepareNativeAttachmentImage(context.Background(), "image/png", data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := image.Decode(bytes.NewReader(result.Data))
	if err != nil {
		t.Fatal(err)
	}
	if result.ContentType != "image/png" || decoded.Bounds().Dx() != 2048 || decoded.Bounds().Dy() != 682 {
		t.Fatalf("incorrect normalized image: %s %v", result.ContentType, decoded.Bounds())
	}
	if _, _, _, alpha := decoded.At(0, 0).RGBA(); alpha != 0 {
		t.Fatal("normalization removed transparency")
	}
}

func TestPrepareNativeAttachmentImageRejectsInvalidAndOversizedSources(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	// A valid PNG header must be rejected before allocating its claimed raster.
	oversized := append([]byte(nil), data.Bytes()...)
	binary.BigEndian.PutUint32(oversized[16:20], 9000)
	binary.BigEndian.PutUint32(oversized[20:24], 9000)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	for _, test := range []struct {
		name, contentType, code string
		data                    []byte
	}{
		{"malformed", "image/jpeg", "attachment_image_invalid", []byte("not an image")},
		{"mismatched", "image/jpeg", "attachment_image_invalid", data.Bytes()},
		{"pixel_budget", "image/png", "attachment_image_dimensions_exceeded", oversized},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := prepareNativeAttachmentImage(context.Background(), test.contentType, test.data)
			if err == nil || nativeAttachmentFailureCode(err) != test.code {
				t.Fatalf("expected %s, got %v", test.code, err)
			}
		})
	}
}
