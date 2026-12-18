package dataprocess

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"

	"github.com/multica-ai/multica/server/pkg/annotation"
)

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// TransformDimensions returns the new (width, height) after applying steps.
func TransformDimensions(w, h int, steps []AugmentStep) (int, int) {
	cw, ch := w, h
	for _, st := range steps {
		switch st.Op {
		case OpRotate90, OpRotate270:
			cw, ch = ch, cw
		}
	}
	return cw, ch
}

// TransformPoint applies a sequence of orthogonal geometric ops to a point (x, y)
// in image pixel coordinates [0..W] x [0..H].
func TransformPoint(x, y float64, w, h int, steps []AugmentStep) (float64, float64) {
	cx, cy := x, y
	cw, ch := float64(w), float64(h)
	for _, st := range steps {
		switch st.Op {
		case OpHorizontalFlip:
			cx = cw - cx
		case OpVerticalFlip:
			cy = ch - cy
		case OpRotate90:
			nx, ny := ch-cy, cx
			cx, cy = nx, ny
			cw, ch = ch, cw
		case OpRotate180:
			cx = cw - cx
			cy = ch - cy
		case OpRotate270:
			nx, ny := cy, cw-cx
			cx, cy = nx, ny
			cw, ch = ch, cw
		}
	}
	return round2(cx), round2(cy)
}

// TransformBBox applies orthogonal geometric steps to a COCO bbox [x, y, bw, bh].
func TransformBBox(b []float64, w, h int, steps []AugmentStep) []float64 {
	if len(b) != 4 {
		return nil
	}
	x, y, bw, bh := b[0], b[1], b[2], b[3]
	cw, ch := float64(w), float64(h)
	for _, st := range steps {
		switch st.Op {
		case OpHorizontalFlip:
			x = cw - (x + bw)
		case OpVerticalFlip:
			y = ch - (y + bh)
		case OpRotate90:
			nx := ch - (y + bh)
			ny := x
			x, y, bw, bh = nx, ny, bh, bw
			cw, ch = ch, cw
		case OpRotate180:
			x = cw - (x + bw)
			y = ch - (y + bh)
		case OpRotate270:
			nx := y
			ny := cw - (x + bw)
			x, y, bw, bh = nx, ny, bh, bw
			cw, ch = ch, cw
		}
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if x+bw > cw {
		bw = math.Max(0, cw-x)
	}
	if y+bh > ch {
		bh = math.Max(0, ch-y)
	}
	return []float64{round2(x), round2(y), round2(bw), round2(bh)}
}

// TransformBinaryGrid transforms a row-major boolean mask (length = w*h) across steps.
func TransformBinaryGrid(grid []bool, w, h int, steps []AugmentStep) ([]bool, int, int) {
	cur := make([]bool, len(grid))
	copy(cur, grid)
	cw, ch := w, h
	for _, st := range steps {
		switch st.Op {
		case OpHorizontalFlip:
			next := make([]bool, cw*ch)
			for y := 0; y < ch; y++ {
				for x := 0; x < cw; x++ {
					next[y*cw+(cw-1-x)] = cur[y*cw+x]
				}
			}
			cur = next
		case OpVerticalFlip:
			next := make([]bool, cw*ch)
			for y := 0; y < ch; y++ {
				copy(next[(ch-1-y)*cw:(ch-y)*cw], cur[y*cw:(y+1)*cw])
			}
			cur = next
		case OpRotate90:
			nw, nh := ch, cw
			next := make([]bool, nw*nh)
			for y := 0; y < ch; y++ {
				dx := ch - 1 - y
				for x := 0; x < cw; x++ {
					next[x*nw+dx] = cur[y*cw+x]
				}
			}
			cur, cw, ch = next, nw, nh
		case OpRotate180:
			next := make([]bool, cw*ch)
			for y := 0; y < ch; y++ {
				for x := 0; x < cw; x++ {
					next[(ch-1-y)*cw+(cw-1-x)] = cur[y*cw+x]
				}
			}
			cur = next
		case OpRotate270:
			nw, nh := ch, cw
			next := make([]bool, nw*nh)
			for y := 0; y < ch; y++ {
				for x := 0; x < cw; x++ {
					dy := cw - 1 - x
					next[dy*nw+y] = cur[y*cw+x]
				}
			}
			cur, cw, ch = next, nw, nh
		}
	}
	return cur, cw, ch
}

// BinaryGridToCocoRuns encodes a row-major binary grid into column-major COCO RLE run lengths.
func BinaryGridToCocoRuns(grid []bool, w, h int) []int {
	runs := make([]int, 0, 64)
	curVal := false
	runLen := 0
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			v := grid[y*w+x]
			if v == curVal {
				runLen++
			} else {
				runs = append(runs, runLen)
				curVal = v
				runLen = 1
			}
		}
	}
	runs = append(runs, runLen)
	return runs
}

// TransformGrayMaskPNG applies orthogonal geometric steps to a grayscale/indexed PNG mask.
func TransformGrayMaskPNG(rawPNG []byte, steps []AugmentStep) ([]byte, int, int, error) {
	img, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode mask png: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	gray := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			gray.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	cw, ch := w, h
	for _, st := range steps {
		switch st.Op {
		case OpHorizontalFlip:
			next := image.NewGray(image.Rect(0, 0, cw, ch))
			for y := 0; y < ch; y++ {
				for x := 0; x < cw; x++ {
					next.Pix[y*next.Stride+(cw-1-x)] = gray.Pix[y*gray.Stride+x]
				}
			}
			gray = next
		case OpVerticalFlip:
			next := image.NewGray(image.Rect(0, 0, cw, ch))
			for y := 0; y < ch; y++ {
				copy(next.Pix[(ch-1-y)*next.Stride:(ch-1-y)*next.Stride+cw], gray.Pix[y*gray.Stride:y*gray.Stride+cw])
			}
			gray = next
		case OpRotate90:
			nw, nh := ch, cw
			next := image.NewGray(image.Rect(0, 0, nw, nh))
			for y := 0; y < ch; y++ {
				dx := ch - 1 - y
				for x := 0; x < cw; x++ {
					next.Pix[x*next.Stride+dx] = gray.Pix[y*gray.Stride+x]
				}
			}
			gray, cw, ch = next, nw, nh
		case OpRotate180:
			next := image.NewGray(image.Rect(0, 0, cw, ch))
			for y := 0; y < ch; y++ {
				for x := 0; x < cw; x++ {
					next.Pix[(ch-1-y)*next.Stride+(cw-1-x)] = gray.Pix[y*gray.Stride+x]
				}
			}
			gray = next
		case OpRotate270:
			nw, nh := ch, cw
			next := image.NewGray(image.Rect(0, 0, nw, nh))
			for y := 0; y < ch; y++ {
				for x := 0; x < cw; x++ {
					dy := cw - 1 - x
					next.Pix[dy*next.Stride+y] = gray.Pix[y*gray.Stride+x]
				}
			}
			gray, cw, ch = next, nw, nh
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, gray); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), cw, ch, nil
}

// TransformCocoAnnotation transforms bbox, polygon rings, and RLE segmentations losslessly.
// For png_ref segmentations, the caller supplies the transformed object_key/sha256 if changed.
func TransformCocoAnnotation(ann annotation.CocoAnnotation, imgW, imgH int, steps []AugmentStep) (annotation.CocoAnnotation, error) {
	out := ann
	out.Origin = "augmented"
	if len(ann.BBox) == 4 {
		out.BBox = TransformBBox(ann.BBox, imgW, imgH, steps)
	}
	switch ann.Segmentation.Kind {
	case "polygon":
		newPolys := make([][]float64, 0, len(ann.Segmentation.Polygons))
		for _, ring := range ann.Segmentation.Polygons {
			if len(ring) < 6 || len(ring)%2 != 0 {
				continue
			}
			nr := make([]float64, len(ring))
			for i := 0; i < len(ring); i += 2 {
				nx, ny := TransformPoint(ring[i], ring[i+1], imgW, imgH, steps)
				nr[i], nr[i+1] = nx, ny
			}
			newPolys = append(newPolys, nr)
		}
		out.Segmentation = annotation.CocoSegmentation{
			Kind:     "polygon",
			Polygons: newPolys,
		}
	case "rle_compressed", "rle_counts":
		mh, mw, runs, ok, err := annotation.DecodeMaskRuns(ann.Segmentation)
		if err != nil {
			return out, fmt.Errorf("decode rle segmentation for annotation %d: %w", ann.ID, err)
		}
		if ok {
			grid := annotation.MaskToBinaryGrid(mh, mw, runs)
			tGrid, nw, nh := TransformBinaryGrid(grid, mw, mh, steps)
			tRuns := BinaryGridToCocoRuns(tGrid, nw, nh)
			if ann.Segmentation.Kind == "rle_compressed" {
				out.Segmentation = annotation.CocoSegmentation{
					Kind:      "rle_compressed",
					Size:      [2]int{nh, nw},
					CountsStr: annotation.EncodeCocoRLE(tRuns),
				}
			} else {
				out.Segmentation = annotation.CocoSegmentation{
					Kind:       "rle_counts",
					Size:       [2]int{nh, nw},
					CountsRuns: tRuns,
				}
			}
		}
	case "png_ref":
		nw, nh := TransformDimensions(imgW, imgH, steps)
		out.Segmentation = annotation.CocoSegmentation{
			Kind:      "png_ref",
			Size:      [2]int{nh, nw},
			ObjectKey: ann.Segmentation.ObjectKey,
			SHA256:    ann.Segmentation.SHA256,
		}
	}
	return out, nil
}
