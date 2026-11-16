package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	"github.com/multica-ai/multica/server/pkg/llm"
	"golang.org/x/image/draw"
)

// Bound decoded raster memory independently from encoded upload bytes.
var nativeImageDecoders = make(chan struct{}, 2)

type nativeAttachmentInputError struct {
	code string
	err  error
}

func (e *nativeAttachmentInputError) Error() string { return e.err.Error() }
func (e *nativeAttachmentInputError) Unwrap() error { return e.err }

func nativeAttachmentError(code, message string) error {
	return &nativeAttachmentInputError{code: code, err: errors.New(message)}
}

func nativeAttachmentFailureCode(err error) string {
	var inputError *nativeAttachmentInputError
	if errors.As(err, &inputError) {
		return inputError.code
	}
	return "attachment_input_unavailable"
}

// prepareNativeAttachmentImage projects an upload into model input without
// modifying the stored object or its durable attachment reference.
func prepareNativeAttachmentImage(ctx context.Context, contentType string, data []byte) (llm.ImageInput, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	actualType := map[string]string{"jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif"}[format]
	if err != nil || actualType == "" || actualType != contentType {
		return llm.ImageInput{}, nativeAttachmentError("attachment_image_invalid", "attachment bytes do not match a supported PNG, JPEG or GIF image")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 65535 || config.Height > 65535 || int64(config.Width)*int64(config.Height) > 64_000_000 {
		return llm.ImageInput{}, nativeAttachmentError("attachment_image_dimensions_exceeded", fmt.Sprintf("image dimensions %dx%d exceed the 64 megapixel source limit", config.Width, config.Height))
	}
	if config.Width <= 2048 && config.Height <= 2048 {
		return llm.ImageInput{ContentType: contentType, Data: data}, nil
	}
	select {
	case nativeImageDecoders <- struct{}{}:
		defer func() { <-nativeImageDecoders }()
	case <-ctx.Done():
		return llm.ImageInput{}, ctx.Err()
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return llm.ImageInput{}, nativeAttachmentError("attachment_image_invalid", "image data could not be decoded")
	}
	scale := 2048.0 / float64(max(config.Width, config.Height))
	width, height := max(1, int(math.Floor(float64(config.Width)*scale))), max(1, int(math.Floor(float64(config.Height)*scale)))
	for {
		if err := ctx.Err(); err != nil {
			return llm.ImageInput{}, err
		}
		variant := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.ApproxBiLinear.Scale(variant, variant.Bounds(), source, source.Bounds(), draw.Src, nil)
		var encoded bytes.Buffer
		outputType := "image/jpeg"
		if contentType == "image/png" || contentType == "image/gif" {
			outputType = "image/png"
			err = png.Encode(&encoded, variant)
		} else {
			err = jpeg.Encode(&encoded, variant, &jpeg.Options{Quality: 85})
		}
		if err != nil {
			return llm.ImageInput{}, nativeAttachmentError("attachment_image_invalid", "image could not be encoded for model input")
		}
		if encoded.Len() <= 4<<20 {
			return llm.ImageInput{ContentType: outputType, Data: encoded.Bytes()}, nil
		}
		width, height = max(1, width/2), max(1, height/2)
	}
}
