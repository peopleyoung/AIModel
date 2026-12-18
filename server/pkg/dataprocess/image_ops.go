// Package dataprocess provides pure-Go dataset processing primitives:
// lossless orthogonal + photometric data augmentation with COCO annotation
// synchronization, dataset quality analysis & deduplication (SHA-256 + dHash +
// Laplacian blur + exposure), multi-dataset COCO merge, safe ffprobe/ffmpeg
// video frame extraction, guarded local directory browsing, and model-asset
// selection for automated pre-annotation.
package dataprocess

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"math/bits"
	"math/rand/v2"
	"path"
	"slices"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	MaxAugmentMultiplier = 10.0
	MinAugmentMultiplier = 1.1
	MaxOutputImages      = 20000
	MaxOutputBytes       = int64(10) << 30 // 10 GiB per job
	DefaultJPEGQuality   = 92
)

// AugmentOp enumerates supported lossless orthogonal geometric and photometric
// augmentation operators. Arbitrary-angle rotation is intentionally omitted so
// every geometric transform preserves 100% pixel fidelity and exact annotations.
type AugmentOp string

const (
	OpHorizontalFlip AugmentOp = "horizontal_flip"
	OpVerticalFlip   AugmentOp = "vertical_flip"
	OpRotate90       AugmentOp = "rotate_90"
	OpRotate180      AugmentOp = "rotate_180"
	OpRotate270      AugmentOp = "rotate_270"
	OpBrightness     AugmentOp = "brightness"
	OpContrast       AugmentOp = "contrast"
	OpGamma          AugmentOp = "gamma"
)

var DefaultAugmentOps = []AugmentOp{
	OpHorizontalFlip,
	OpVerticalFlip,
	OpRotate90,
	OpRotate180,
	OpRotate270,
	OpBrightness,
	OpContrast,
	OpGamma,
}

func IsValidAugmentOp(op AugmentOp) bool {
	switch op {
	case OpHorizontalFlip, OpVerticalFlip, OpRotate90, OpRotate180, OpRotate270, OpBrightness, OpContrast, OpGamma:
		return true
	default:
		return false
	}
}

func IsGeometricOp(op AugmentOp) bool {
	switch op {
	case OpHorizontalFlip, OpVerticalFlip, OpRotate90, OpRotate180, OpRotate270:
		return true
	default:
		return false
	}
}

func IsPhotometricOp(op AugmentOp) bool {
	switch op {
	case OpBrightness, OpContrast, OpGamma:
		return true
	default:
		return false
	}
}

// AugmentStep is one concrete operator + parameter applied in sequence.
type AugmentStep struct {
	Op     AugmentOp `json:"op"`
	Factor float64   `json:"factor,omitempty"` // brightness/contrast factor or gamma exponent
}

// AugmentParams configures a dataset augmentation job.
type AugmentParams struct {
	Multiplier        float64     `json:"multiplier"`
	IncludeOriginals  bool        `json:"include_originals"`
	Ops               []AugmentOp `json:"ops"`
	Seed              int64       `json:"seed,omitempty"`
	BrightnessRange   [2]float64  `json:"brightness_range,omitempty"`
	ContrastRange     [2]float64  `json:"contrast_range,omitempty"`
	GammaRange        [2]float64  `json:"gamma_range,omitempty"`
	JPEGQuality       int         `json:"jpeg_quality,omitempty"`
	RequireReReview   bool        `json:"require_re_review,omitempty"`
	MaxOutputImages   int         `json:"max_output_images,omitempty"`
}

// NormalizeAugmentParams validates and applies defaults + hard safety guardrails.
func NormalizeAugmentParams(in AugmentParams, sourceImageCount int) (AugmentParams, error) {
	if sourceImageCount <= 0 {
		return AugmentParams{}, errors.New("source dataset has no images to augment")
	}
	p := in
	if p.Multiplier == 0 {
		p.Multiplier = 2.0
	}
	if math.IsNaN(p.Multiplier) || math.IsInf(p.Multiplier, 0) || p.Multiplier < MinAugmentMultiplier || p.Multiplier > MaxAugmentMultiplier {
		return AugmentParams{}, fmt.Errorf("multiplier must be between %.1f and %.1f", MinAugmentMultiplier, MaxAugmentMultiplier)
	}
	if len(p.Ops) == 0 {
		p.Ops = slices.Clone(DefaultAugmentOps)
	} else {
		seen := map[AugmentOp]bool{}
		clean := make([]AugmentOp, 0, len(p.Ops))
		for _, op := range p.Ops {
			if !IsValidAugmentOp(op) {
				return AugmentParams{}, fmt.Errorf("unsupported augmentation operator %q", op)
			}
			if !seen[op] {
				seen[op] = true
				clean = append(clean, op)
			}
		}
		p.Ops = clean
	}
	if p.BrightnessRange[0] == 0 && p.BrightnessRange[1] == 0 {
		p.BrightnessRange = [2]float64{0.75, 1.25}
	}
	if p.BrightnessRange[0] < 0.4 || p.BrightnessRange[1] > 1.8 || p.BrightnessRange[0] >= p.BrightnessRange[1] {
		return AugmentParams{}, errors.New("brightness_range must satisfy 0.4 <= min < max <= 1.8")
	}
	if p.ContrastRange[0] == 0 && p.ContrastRange[1] == 0 {
		p.ContrastRange = [2]float64{0.75, 1.25}
	}
	if p.ContrastRange[0] < 0.4 || p.ContrastRange[1] > 1.8 || p.ContrastRange[0] >= p.ContrastRange[1] {
		return AugmentParams{}, errors.New("contrast_range must satisfy 0.4 <= min < max <= 1.8")
	}
	if p.GammaRange[0] == 0 && p.GammaRange[1] == 0 {
		p.GammaRange = [2]float64{0.7, 1.5}
	}
	if p.GammaRange[0] < 0.4 || p.GammaRange[1] > 2.5 || p.GammaRange[0] >= p.GammaRange[1] {
		return AugmentParams{}, errors.New("gamma_range must satisfy 0.4 <= min < max <= 2.5")
	}
	if p.JPEGQuality <= 0 {
		p.JPEGQuality = DefaultJPEGQuality
	}
	if p.JPEGQuality < 50 || p.JPEGQuality > 100 {
		return AugmentParams{}, errors.New("jpeg_quality must be between 50 and 100")
	}
	if p.Seed == 0 {
		p.Seed = 42
	}
	limit := MaxOutputImages
	if p.MaxOutputImages > 0 && p.MaxOutputImages < limit {
		limit = p.MaxOutputImages
	}
	p.MaxOutputImages = limit

	targetTotal := int(math.Round(float64(sourceImageCount) * p.Multiplier))
	if p.IncludeOriginals && targetTotal <= sourceImageCount {
		targetTotal = sourceImageCount + 1
	}
	if targetTotal > limit {
		return AugmentParams{}, fmt.Errorf("requested output size %d exceeds maximum allowed limit %d (reduce multiplier or split dataset)", targetTotal, limit)
	}

	// Verify discrete-only pools cannot silently produce identical duplicates.
	geomCount := 0
	photoCount := 0
	for _, op := range p.Ops {
		if IsGeometricOp(op) {
			geomCount++
		} else if IsPhotometricOp(op) {
			photoCount++
		}
	}
	if photoCount == 0 {
		maxVariantsPerImage := geomCount
		neededMaxPerImage := int(math.Ceil(float64(targetTotal) / float64(sourceImageCount)))
		if p.IncludeOriginals {
			neededMaxPerImage = int(math.Ceil(float64(targetTotal-sourceImageCount) / float64(sourceImageCount)))
		}
		if neededMaxPerImage > maxVariantsPerImage {
			maxMult := float64(maxVariantsPerImage)
			if p.IncludeOriginals {
				maxMult = float64(1 + maxVariantsPerImage)
			}
			return AugmentParams{}, fmt.Errorf("selected discrete geometric operators (%d) support at most %.1fx unique expansion without photometric operators", geomCount, maxMult)
		}
	}
	return p, nil
}

// PlannedVariant specifies one deterministic augmented output image derived from a source index.
type PlannedVariant struct {
	SourceIndex int           `json:"source_index"`
	VariantIdx  int           `json:"variant_idx"`
	Steps       []AugmentStep `json:"steps"`
	Tag         string        `json:"tag"`
}

// PlanAugmentations deterministically assigns non-duplicate operator combinations
// across source images so the total output matches multiplier precisely.
func PlanAugmentations(p AugmentParams, sourceHashes []string) []PlannedVariant {
	n := len(sourceHashes)
	if n == 0 {
		return nil
	}
	targetTotal := int(math.Round(float64(n) * p.Multiplier))
	extra := targetTotal
	if p.IncludeOriginals {
		extra = max(1, targetTotal-n)
	}

	geomOps := make([]AugmentOp, 0, 5)
	photoOps := make([]AugmentOp, 0, 3)
	for _, op := range p.Ops {
		if IsGeometricOp(op) {
			geomOps = append(geomOps, op)
		} else if IsPhotometricOp(op) {
			photoOps = append(photoOps, op)
		}
	}

	// Distribute extra variants evenly across all source images.
	basePerImg := extra / n
	rem := extra % n
	counts := make([]int, n)
	for i := range n {
		counts[i] = basePerImg
	}
	if rem > 0 {
		permRng := rand.New(rand.NewPCG(uint64(p.Seed), 0x9e3779b97f4a7c15))
		order := permRng.Perm(n)
		for i := range rem {
			counts[order[i]]++
		}
	}

	sampleFactor := func(rng *rand.Rand, rngRange [2]float64) float64 {
		// Avoid near-1.0 no-op adjustments by sampling away from [0.95, 1.05] when possible.
		lo, hi := rngRange[0], rngRange[1]
		for attempt := 0; attempt < 8; attempt++ {
			v := lo + rng.Float64()*(hi-lo)
			v = math.Round(v*100) / 100
			if math.Abs(v-1.0) >= 0.06 || hi-lo < 0.15 {
				return v
			}
		}
		return math.Round((lo+(hi-lo)*0.25)*100) / 100
	}

	variants := make([]PlannedVariant, 0, extra)
	for srcIdx, count := range counts {
		if count <= 0 {
			continue
		}
		h := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", p.Seed, srcIdx, sourceHashes[srcIdx])))
		rng := rand.New(rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:16])))
		usedKeys := map[string]bool{}
		for vIdx := 1; vIdx <= count; vIdx++ {
			var steps []AugmentStep
			var tag string
			for attempt := 0; attempt < 32; attempt++ {
				steps = steps[:0]
				parts := make([]string, 0, 3)

				// Choose at most 1 geometric op (cycling through available geometric ops first when possible).
				if len(geomOps) > 0 {
					useGeom := len(photoOps) == 0 || attempt > 0 || (vIdx-1) < len(geomOps) || rng.IntN(3) != 0
					if useGeom {
						var gOp AugmentOp
						if attempt == 0 && (vIdx-1) < len(geomOps) {
							gOp = geomOps[(vIdx-1)%len(geomOps)]
						} else {
							gOp = geomOps[rng.IntN(len(geomOps))]
						}
						steps = append(steps, AugmentStep{Op: gOp})
						parts = append(parts, shortOpTag(gOp))
					}
				}
				// Choose 0..2 photometric ops (mandatory if no geometric op was picked).
				if len(photoOps) > 0 {
					needPhoto := len(steps) == 0 || attempt > 0 || vIdx > len(geomOps) || rng.IntN(2) == 0
					if needPhoto {
						numPhoto := 1
						if len(photoOps) >= 2 && (attempt > 4 || rng.IntN(3) == 0) {
							numPhoto = 2
						}
						perm := rng.Perm(len(photoOps))
						for j := 0; j < numPhoto; j++ {
							pOp := photoOps[perm[j]]
							var factor float64
							switch pOp {
							case OpBrightness:
								factor = sampleFactor(rng, p.BrightnessRange)
							case OpContrast:
								factor = sampleFactor(rng, p.ContrastRange)
							case OpGamma:
								factor = sampleFactor(rng, p.GammaRange)
							}
							steps = append(steps, AugmentStep{Op: pOp, Factor: factor})
							parts = append(parts, fmt.Sprintf("%s%.2f", shortOpTag(pOp), factor))
						}
					}
				}
				key := strings.Join(parts, "_")
				if len(steps) > 0 && !usedKeys[key] {
					usedKeys[key] = true
					tag = key
					break
				}
			}
			if len(steps) > 0 {
				variants = append(variants, PlannedVariant{
					SourceIndex: srcIdx,
					VariantIdx:  vIdx,
					Steps:       slices.Clone(steps),
					Tag:         tag,
				})
			}
		}
	}
	return variants
}

func shortOpTag(op AugmentOp) string {
	switch op {
	case OpHorizontalFlip:
		return "hflip"
	case OpVerticalFlip:
		return "vflip"
	case OpRotate90:
		return "rot90"
	case OpRotate180:
		return "rot180"
	case OpRotate270:
		return "rot270"
	case OpBrightness:
		return "bri"
	case OpContrast:
		return "con"
	case OpGamma:
		return "gam"
	default:
		return string(op)
	}
}

// AugmentedRelativePath builds a deterministic, collision-free relative path for an augmented image.
func AugmentedRelativePath(origRelPath string, tag string, variantIdx int) string {
	dir := path.Dir(origRelPath)
	base := path.Base(origRelPath)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if ext == "" {
		ext = ".jpg"
	}
	safeTag := strings.NewReplacer(".", "p", "/", "_", "\\", "_", " ", "_").Replace(tag)
	name := fmt.Sprintf("%s__aug_%02d_%s%s", stem, variantIdx, safeTag, ext)
	if dir == "." || dir == "" {
		return name
	}
	return path.Join(dir, name)
}

func toNRGBA(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok && n.Rect.Min.X == 0 && n.Rect.Min.Y == 0 {
		clone := image.NewNRGBA(n.Rect)
		copy(clone.Pix, n.Pix)
		return clone
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

// ApplyAugmentSteps transforms an image in sequence using lossless orthogonal
// geometric transforms and LUT-accelerated photometric ops.
func ApplyAugmentSteps(src image.Image, steps []AugmentStep) *image.NRGBA {
	cur := toNRGBA(src)
	for _, st := range steps {
		switch st.Op {
		case OpHorizontalFlip:
			cur = flipHorizontalNRGBA(cur)
		case OpVerticalFlip:
			cur = flipVerticalNRGBA(cur)
		case OpRotate90:
			cur = rotate90NRGBA(cur)
		case OpRotate180:
			cur = rotate180NRGBA(cur)
		case OpRotate270:
			cur = rotate270NRGBA(cur)
		case OpBrightness:
			applyBrightnessLUT(cur, st.Factor)
		case OpContrast:
			applyContrastLUT(cur, st.Factor)
		case OpGamma:
			applyGammaLUT(cur, st.Factor)
		}
	}
	return cur
}

func flipHorizontalNRGBA(src *image.NRGBA) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sRow := y * src.Stride
		dRow := y * dst.Stride
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + (w-1-x)*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

func flipVerticalNRGBA(src *image.NRGBA) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		sOff := y * src.Stride
		dOff := (h - 1 - y) * dst.Stride
		copy(dst.Pix[dOff:dOff+rowBytes], src.Pix[sOff:sOff+rowBytes])
	}
	return dst
}

// rotate90NRGBA rotates clockwise 90 degrees: (x, y) -> (H-1-y, x), new size (H, W).
func rotate90NRGBA(src *image.NRGBA) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		sRow := y * src.Stride
		dx := h - 1 - y
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := x*dst.Stride + dx*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

func rotate180NRGBA(src *image.NRGBA) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sRow := y * src.Stride
		dRow := (h - 1 - y) * dst.Stride
		for x := 0; x < w; x++ {
			so := sRow + x*4
			do := dRow + (w-1-x)*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

// rotate270NRGBA rotates clockwise 270 degrees (90 CCW): (x, y) -> (y, W-1-x), new size (H, W).
func rotate270NRGBA(src *image.NRGBA) *image.NRGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		sRow := y * src.Stride
		for x := 0; x < w; x++ {
			so := sRow + x*4
			dy := w - 1 - x
			do := dy*dst.Stride + y*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func applyRGBLUT(img *image.NRGBA, lut [256]uint8) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for i := 0; i < len(row); i += 4 {
			row[i] = lut[row[i]]
			row[i+1] = lut[row[i+1]]
			row[i+2] = lut[row[i+2]]
		}
	}
}

func applyBrightnessLUT(img *image.NRGBA, factor float64) {
	if factor <= 0 {
		return
	}
	var lut [256]uint8
	for i := range 256 {
		lut[i] = clampByte(float64(i) * factor)
	}
	applyRGBLUT(img, lut)
}

func applyContrastLUT(img *image.NRGBA, factor float64) {
	if factor <= 0 {
		return
	}
	var lut [256]uint8
	for i := range 256 {
		lut[i] = clampByte((float64(i)-128.0)*factor + 128.0)
	}
	applyRGBLUT(img, lut)
}

func applyGammaLUT(img *image.NRGBA, gamma float64) {
	if gamma <= 0 {
		return
	}
	var lut [256]uint8
	for i := range 256 {
		lut[i] = clampByte(math.Pow(float64(i)/255.0, gamma) * 255.0)
	}
	applyRGBLUT(img, lut)
}

// EncodeImage encodes an image matching the desired extension (PNG for .png, JPEG otherwise).
func EncodeImage(img image.Image, ext string, jpegQuality int) ([]byte, string, error) {
	if jpegQuality <= 0 {
		jpegQuality = DefaultJPEGQuality
	}
	var buf bytes.Buffer
	switch strings.ToLower(ext) {
	case ".png":
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/png", nil
	default:
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
}

// ImageQualityMetrics summarizes pixel-level quality & perceptual fingerprint for one image.
type ImageQualityMetrics struct {
	Corrupt         bool    `json:"corrupt"`
	Error           string  `json:"error,omitempty"`
	Format          string  `json:"format,omitempty"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	SHA256          string  `json:"sha256"`
	BlurVariance    float64 `json:"blur_variance"`
	MeanBrightness  float64 `json:"mean_brightness"`
	DHash           uint64  `json:"dhash"`
}

// InspectImageBytes decodes raw image bytes and computes quality diagnostics + 64-bit dHash.
func InspectImageBytes(raw []byte) ImageQualityMetrics {
	sum := sha256.Sum256(raw)
	out := ImageQualityMetrics{SHA256: hex.EncodeToString(sum[:])}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		out.Corrupt = true
		out.Error = err.Error()
		return out
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		out.Corrupt = true
		out.Error = "image has zero dimensions"
		return out
	}
	out.Format = format
	out.Width = w
	out.Height = h
	out.DHash = ComputeDHash(img)
	out.BlurVariance, out.MeanBrightness = ComputeBlurAndBrightness(img)
	return out
}

func grayAt(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	// Rec.601 luma scaled to [0, 255].
	return (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 257.0
}

// ComputeDHash computes a 64-bit horizontal difference hash on a 9x8 grayscale grid.
func ComputeDHash(img image.Image) uint64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0
	}
	var grid [8][9]float64
	for gy := 0; gy < 8; gy++ {
		sy := b.Min.Y + (gy*h)/8 + h/16
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		for gx := 0; gx < 9; gx++ {
			sx := b.Min.X + (gx*w)/9 + w/18
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			grid[gy][gx] = grayAt(img.At(sx, sy))
		}
	}
	var hash uint64
	bit := uint(0)
	for gy := 0; gy < 8; gy++ {
		for gx := 0; gx < 8; gx++ {
			if grid[gy][gx] > grid[gy][gx+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return hash
}

// HammingDistance64 returns the bit distance between two 64-bit dHashes.
func HammingDistance64(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}

// ComputeBlurAndBrightness downsamples to <= 256px longest side and computes
// the 4-neighbor Laplacian variance (focus sharpness) and mean luma [0, 255].
func ComputeBlurAndBrightness(img image.Image) (blurVar float64, meanBright float64) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 3 || h < 3 {
		return 0, 0
	}
	scale := 1.0
	maxDim := max(w, h)
	if maxDim > 256 {
		scale = 256.0 / float64(maxDim)
	}
	sw := max(3, int(math.Round(float64(w)*scale)))
	sh := max(3, int(math.Round(float64(h)*scale)))
	gray := make([]float64, sw*sh)
	var sumBright float64
	for y := 0; y < sh; y++ {
		sy := b.Min.Y + (y*h)/sh
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		for x := 0; x < sw; x++ {
			sx := b.Min.X + (x*w)/sw
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			v := grayAt(img.At(sx, sy))
			gray[y*sw+x] = v
			sumBright += v
		}
	}
	meanBright = math.Round((sumBright/float64(sw*sh))*100) / 100

	var sumLap, sumLapSq float64
	count := 0
	for y := 1; y < sh-1; y++ {
		row := y * sw
		for x := 1; x < sw-1; x++ {
			lap := gray[row-sw+x] + gray[row+sw+x] + gray[row+x-1] + gray[row+x+1] - 4*gray[row+x]
			sumLap += lap
			sumLapSq += lap * lap
			count++
		}
	}
	if count == 0 {
		return 0, meanBright
	}
	meanLap := sumLap / float64(count)
	variance := sumLapSq/float64(count) - meanLap*meanLap
	if variance < 0 {
		variance = 0
	}
	return math.Round(variance*100) / 100, meanBright
}

// ClusterNearDuplicates groups item indices whose 64-bit dHashes are within
// maxDist Hamming distance using 4x16-bit pigeonhole bucketing (fast for
// large datasets when maxDist <= 3) and direct pairwise comparison otherwise.
func ClusterNearDuplicates(hashes []uint64, maxDist int) [][]int {
	n := len(hashes)
	if n < 2 || maxDist < 0 {
		return nil
	}
	parent := make([]int, n)
	for i := range n {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}

	if maxDist <= 3 && n > 256 {
		// Pigeonhole principle: at most 3 differing bits across 4 16-bit bands
		// implies at least one band matches identically.
		var buckets [4]map[uint16][]int
		for b := range 4 {
			buckets[b] = make(map[uint16][]int, n)
		}
		for i, h := range hashes {
			for b := range 4 {
				band := uint16((h >> (uint(b) * 16)) & 0xffff)
				for _, prev := range buckets[b][band] {
					if HammingDistance64(h, hashes[prev]) <= maxDist {
						union(prev, i)
					}
				}
				buckets[b][band] = append(buckets[b][band], i)
			}
		}
	} else {
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if HammingDistance64(hashes[i], hashes[j]) <= maxDist {
					union(i, j)
				}
			}
		}
	}

	groupsMap := map[int][]int{}
	for i := range n {
		r := find(i)
		groupsMap[r] = append(groupsMap[r], i)
	}
	groups := make([][]int, 0)
	for _, g := range groupsMap {
		if len(g) > 1 {
			slices.Sort(g)
			groups = append(groups, g)
		}
	}
	slices.SortFunc(groups, func(a, b []int) int {
		if a[0] < b[0] {
			return -1
		}
		if a[0] > b[0] {
			return 1
		}
		return 0
	})
	return groups
}
