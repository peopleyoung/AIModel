// Package annotation defines built-in annotation schemas, geometry validation
// (2D bbox, polygon, segmentation mask with COCO RLE + overflow storage), and
// dataset export formats (COCO 1.0, YOLO, PNG index masks, review receipts).
package annotation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"regexp"
	"slices"
	"strings"
)

const (
	GeomBBox    = "bbox"
	GeomPolygon = "polygon"
	GeomMask    = "mask"

	OriginHuman      = "human"
	OriginAIDraft    = "ai_draft"
	OriginAIAccepted = "ai_accepted"
	OriginAIModified = "ai_modified"

	// InlineRLEMaxBytes caps inline RLE payload stored in PostgreSQL JSONB.
	// Masks exceeding this threshold spill to managed asset object storage.
	InlineRLEMaxBytes = 64 * 1024
)

var (
	labelIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	hexColorRegex  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// LabelDefinition defines a class label with stable ID, display name, hex color,
// optional hotkey, and allowed geometry types.
type LabelDefinition struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Color         string   `json:"color"`
	Hotkey        string   `json:"hotkey,omitempty"`
	GeometryTypes []string `json:"geometry_types,omitempty"`
	Description   string   `json:"description,omitempty"`
}

// SpecPayload holds the immutable label specification snapshot for a dataset/task.
type SpecPayload struct {
	SpecVersion   string            `json:"spec_version"`
	Instructions  string            `json:"instructions"`
	GeometryTypes []string          `json:"geometry_types"`
	Labels        []LabelDefinition `json:"labels"`
	AllowEmpty    bool              `json:"allow_empty"`
}

// MaskData stores a binary segmentation mask in COCO compressed RLE (or
// uncompressed integer counts) or references an external PNG mask in object storage.
type MaskData struct {
	Encoding  string `json:"encoding"`             // "coco_rle" | "rle_counts" | "png_ref"
	Size      [2]int `json:"size"`                 // [height, width]
	Counts    string `json:"counts,omitempty"`     // COCO compressed RLE string (for coco_rle)
	Runs      []int  `json:"runs,omitempty"`       // Uncompressed run lengths starting with 0s (for rle_counts)
	ObjectKey string `json:"object_key,omitempty"` // Managed object key when spilled to storage
	SHA256    string `json:"sha256,omitempty"`
}

// Mark represents a single annotation instance in original image pixel coordinates.
type Mark struct {
	ID       string         `json:"id"`
	LabelID  string         `json:"label_id"`
	Type     string         `json:"type"`               // "bbox" | "polygon" | "mask"
	BBox     *[4]float64    `json:"bbox,omitempty"`     // [x, y, width, height]
	Polygons [][][2]float64 `json:"polygons,omitempty"` // rings of [x, y] pixel points
	Mask     *MaskData      `json:"mask,omitempty"`
	Area     float64        `json:"area,omitempty"`
	Origin   string         `json:"origin,omitempty"` // human | ai_draft | ai_accepted | ai_modified
	Score    *float64       `json:"score,omitempty"`
	Note     string         `json:"note,omitempty"`
}

// ValidateSpec validates and normalizes an annotation specification.
func ValidateSpec(spec SpecPayload) (SpecPayload, error) {
	spec.SpecVersion = strings.TrimSpace(spec.SpecVersion)
	if spec.SpecVersion == "" {
		spec.SpecVersion = "v1"
	}
	if len(spec.SpecVersion) > 64 {
		return spec, errors.New("spec_version exceeds 64 characters")
	}
	if len(spec.Instructions) > 8000 {
		return spec, errors.New("instructions exceed 8000 characters")
	}
	if len(spec.GeometryTypes) == 0 {
		spec.GeometryTypes = []string{GeomBBox, GeomPolygon, GeomMask}
	}
	seenGeom := map[string]bool{}
	validGeoms := make([]string, 0, len(spec.GeometryTypes))
	for _, g := range spec.GeometryTypes {
		if g != GeomBBox && g != GeomPolygon && g != GeomMask {
			return spec, fmt.Errorf("unsupported geometry type %q", g)
		}
		if !seenGeom[g] {
			seenGeom[g] = true
			validGeoms = append(validGeoms, g)
		}
	}
	spec.GeometryTypes = validGeoms

	if len(spec.Labels) == 0 || len(spec.Labels) > 256 {
		return spec, errors.New("provide between 1 and 256 labels")
	}
	seenID := map[string]bool{}
	seenName := map[string]bool{}
	outLabels := make([]LabelDefinition, 0, len(spec.Labels))
	for _, label := range spec.Labels {
		label.ID = strings.TrimSpace(label.ID)
		label.Name = strings.TrimSpace(label.Name)
		label.Color = strings.ToLower(strings.TrimSpace(label.Color))
		label.Hotkey = strings.TrimSpace(label.Hotkey)
		label.Description = strings.TrimSpace(label.Description)
		if !labelIDPattern.MatchString(label.ID) {
			return spec, fmt.Errorf("invalid label id %q", label.ID)
		}
		if label.Name == "" || len(label.Name) > 120 {
			return spec, fmt.Errorf("invalid label name for %q", label.ID)
		}
		if !hexColorRegex.MatchString(label.Color) {
			return spec, fmt.Errorf("label %q requires a #rrggbb hex color", label.ID)
		}
		if len(label.Hotkey) > 4 || len(label.Description) > 1000 {
			return spec, fmt.Errorf("label %q hotkey or description exceeds limit", label.ID)
		}
		if seenID[label.ID] {
			return spec, fmt.Errorf("duplicate label id %q", label.ID)
		}
		if seenName[strings.ToLower(label.Name)] {
			return spec, fmt.Errorf("duplicate label name %q", label.Name)
		}
		seenID[label.ID] = true
		seenName[strings.ToLower(label.Name)] = true
		if len(label.GeometryTypes) == 0 {
			label.GeometryTypes = slices.Clone(spec.GeometryTypes)
		} else {
			for _, g := range label.GeometryTypes {
				if !seenGeom[g] {
					return spec, fmt.Errorf("label %q uses geometry type %q not enabled in spec", label.ID, g)
				}
			}
		}
		outLabels = append(outLabels, label)
	}
	spec.Labels = outLabels
	return spec, nil
}

// ValidateMarks validates and normalizes marks against the spec and image bounds.
// When aiDraft is true, every mark is forced to origin=ai_draft.
func ValidateMarks(spec SpecPayload, width, height int, marks []Mark, isNegative bool, aiDraft bool) ([]Mark, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.New("image dimensions must be positive")
	}
	if len(marks) > 500 {
		return nil, errors.New("at most 500 marks per image are allowed")
	}
	if isNegative && len(marks) > 0 {
		return nil, errors.New("negative sample cannot also contain marks")
	}
	if isNegative && !spec.AllowEmpty {
		return nil, errors.New("specification does not allow negative/empty samples")
	}

	labelMap := make(map[string]LabelDefinition, len(spec.Labels))
	for _, l := range spec.Labels {
		labelMap[l.ID] = l
	}

	out := make([]Mark, 0, len(marks))
	seenMarkID := map[string]bool{}
	for idx, m := range marks {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" {
			m.ID = fmt.Sprintf("m_%d", idx+1)
		}
		if len(m.ID) > 100 || seenMarkID[m.ID] {
			return nil, fmt.Errorf("invalid or duplicate mark id %q", m.ID)
		}
		seenMarkID[m.ID] = true

		label, ok := labelMap[m.LabelID]
		if !ok {
			return nil, fmt.Errorf("unknown label_id %q", m.LabelID)
		}
		if !slices.Contains(spec.GeometryTypes, m.Type) || (len(label.GeometryTypes) > 0 && !slices.Contains(label.GeometryTypes, m.Type)) {
			return nil, fmt.Errorf("geometry type %q is not permitted for label %q", m.Type, m.LabelID)
		}
		if len(m.Note) > 1000 {
			return nil, errors.New("mark note exceeds 1000 characters")
		}

		if aiDraft {
			m.Origin = OriginAIDraft
		} else {
			switch m.Origin {
			case "", OriginHuman, OriginAIAccepted, OriginAIModified:
				if m.Origin == "" {
					m.Origin = OriginHuman
				}
			default:
				return nil, fmt.Errorf("invalid human mark origin %q", m.Origin)
			}
		}

		if m.Score != nil && (math.IsNaN(*m.Score) || math.IsInf(*m.Score, 0) || *m.Score < 0 || *m.Score > 1) {
			return nil, errors.New("mark score must be in [0, 1]")
		}

		switch m.Type {
		case GeomBBox:
			if m.BBox == nil {
				return nil, fmt.Errorf("bbox mark %q missing bbox coordinates", m.ID)
			}
			b, err := normalizeBBox(*m.BBox, width, height)
			if err != nil {
				return nil, fmt.Errorf("bbox mark %q: %w", m.ID, err)
			}
			m.BBox = &b
			m.Area = round2(b[2] * b[3])
			m.Polygons = nil
			m.Mask = nil

		case GeomPolygon:
			if len(m.Polygons) == 0 || len(m.Polygons) > 64 {
				return nil, fmt.Errorf("polygon mark %q must have 1–64 rings", m.ID)
			}
			minX, minY := float64(width), float64(height)
			maxX, maxY := 0.0, 0.0
			totalArea := 0.0
			for rIdx, ring := range m.Polygons {
				if len(ring) < 3 || len(ring) > 4096 {
					return nil, fmt.Errorf("polygon mark %q ring %d must have 3–4096 vertices", m.ID, rIdx)
				}
				for pIdx, pt := range ring {
					if !finite(pt[0]) || !finite(pt[1]) || pt[0] < -1 || pt[1] < -1 || pt[0] > float64(width)+1 || pt[1] > float64(height)+1 {
						return nil, fmt.Errorf("polygon mark %q vertex (%d,%d) out of bounds", m.ID, rIdx, pIdx)
					}
					x := clamp(pt[0], 0, float64(width))
					y := clamp(pt[1], 0, float64(height))
					ring[pIdx] = [2]float64{round2(x), round2(y)}
					if x < minX {
						minX = x
					}
					if y < minY {
						minY = y
					}
					if x > maxX {
						maxX = x
					}
					if y > maxY {
						maxY = y
					}
				}
				totalArea += polygonArea(ring)
			}
			if totalArea <= 0 {
				return nil, fmt.Errorf("polygon mark %q must have positive area", m.ID)
			}
			bbox := [4]float64{round2(minX), round2(minY), round2(maxX - minX), round2(maxY - minY)}
			m.BBox = &bbox
			m.Area = round2(totalArea)
			m.Mask = nil

		case GeomMask:
			if m.Mask == nil {
				return nil, fmt.Errorf("mask mark %q missing mask payload", m.ID)
			}
			if m.Mask.Size[0] != height || m.Mask.Size[1] != width {
				return nil, fmt.Errorf("mask mark %q size %v does not match image [%d, %d]", m.ID, m.Mask.Size, height, width)
			}
			switch m.Mask.Encoding {
			case "rle_counts":
				runs, err := validateRuns(m.Mask.Runs, width*height)
				if err != nil {
					return nil, fmt.Errorf("mask mark %q: %w", m.ID, err)
				}
				// Canonicalize to compressed COCO RLE so storage and COCO export share one compact form.
				counts := EncodeCocoRLE(runs)
				if len(counts) > InlineRLEMaxBytes {
					return nil, fmt.Errorf("mask mark %q compressed RLE exceeds %d bytes; upload as png_ref", m.ID, InlineRLEMaxBytes)
				}
				area, bbox := statsFromRuns(runs, height, width)
				if area == 0 {
					return nil, fmt.Errorf("mask mark %q cannot be empty", m.ID)
				}
				m.Mask.Encoding = "coco_rle"
				m.Mask.Counts = counts
				m.Mask.Runs = nil
				m.Area = float64(area)
				m.BBox = &bbox

			case "coco_rle":
				if len(m.Mask.Counts) == 0 || len(m.Mask.Counts) > InlineRLEMaxBytes {
					return nil, fmt.Errorf("mask mark %q invalid coco_rle length", m.ID)
				}
				runs, err := DecodeCocoRLE(m.Mask.Counts)
				if err != nil {
					return nil, fmt.Errorf("mask mark %q invalid coco_rle: %w", m.ID, err)
				}
				if _, err := validateRuns(runs, width*height); err != nil {
					return nil, fmt.Errorf("mask mark %q: %w", m.ID, err)
				}
				area, bbox := statsFromRuns(runs, height, width)
				if area == 0 {
					return nil, fmt.Errorf("mask mark %q cannot be empty", m.ID)
				}
				m.Mask.Runs = nil
				m.Area = float64(area)
				m.BBox = &bbox

			case "png_ref":
				if strings.TrimSpace(m.Mask.ObjectKey) == "" || len(m.Mask.SHA256) != 64 {
					return nil, fmt.Errorf("mask mark %q png_ref requires object_key and 64-char sha256", m.ID)
				}
				if m.BBox != nil {
					b, err := normalizeBBox(*m.BBox, width, height)
					if err != nil {
						return nil, fmt.Errorf("mask mark %q bbox: %w", m.ID, err)
					}
					m.BBox = &b
				}
			default:
				return nil, fmt.Errorf("mask mark %q unsupported encoding %q", m.ID, m.Mask.Encoding)
			}
			m.Polygons = nil
		default:
			return nil, fmt.Errorf("unsupported mark type %q", m.Type)
		}
		out = append(out, m)
	}
	return out, nil
}

func normalizeBBox(b [4]float64, width, height int) ([4]float64, error) {
	for _, v := range b {
		if !finite(v) {
			return b, errors.New("non-finite coordinate")
		}
	}
	x, y, w, h := b[0], b[1], b[2], b[3]
	if w <= 0 || h <= 0 {
		return b, errors.New("width and height must be positive")
	}
	if x < -1 || y < -1 || x+w > float64(width)+1 || y+h > float64(height)+1 {
		return b, errors.New("coordinates exceed image bounds")
	}
	x = clamp(x, 0, float64(width))
	y = clamp(y, 0, float64(height))
	x2 := clamp(x+w, 0, float64(width))
	y2 := clamp(y+h, 0, float64(height))
	if x2-x <= 0 || y2-y <= 0 {
		return b, errors.New("clamped box has zero area")
	}
	return [4]float64{round2(x), round2(y), round2(x2 - x), round2(y2 - y)}, nil
}

func polygonArea(ring [][2]float64) float64 {
	n := len(ring)
	if n < 3 {
		return 0
	}
	sum := 0.0
	for i := range n {
		j := (i + 1) % n
		sum += ring[i][0]*ring[j][1] - ring[j][0]*ring[i][1]
	}
	return math.Abs(sum) * 0.5
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
func round2(v float64) float64 { return math.Round(v*100) / 100 }

func validateRuns(runs []int, totalPixels int) ([]int, error) {
	if len(runs) == 0 {
		return nil, errors.New("empty run lengths")
	}
	sum := 0
	for _, r := range runs {
		if r < 0 {
			return nil, errors.New("negative run length")
		}
		sum += r
		if sum > totalPixels {
			return nil, errors.New("run lengths exceed total image pixels")
		}
	}
	if sum != totalPixels {
		return nil, fmt.Errorf("run lengths sum %d != total pixels %d", sum, totalPixels)
	}
	return runs, nil
}

// EncodeCocoRLE encodes uncompressed column-major run lengths (starting with
// background 0s) into the standard COCO LEB128 compressed RLE ASCII string.
func EncodeCocoRLE(runs []int) string {
	var buf bytes.Buffer
	for i, run := range runs {
		x := int64(run)
		if i > 2 {
			x -= int64(runs[i-2])
		}
		more := true
		for more {
			c := x & 0x1f
			x >>= 5
			if (c & 0x10) != 0 {
				more = x != -1
			} else {
				more = x != 0
			}
			if more {
				c |= 0x20
			}
			buf.WriteByte(byte(c + 48))
		}
	}
	return buf.String()
}

// PolygonToRLE rasterizes pixel-coordinate polygon rings into column-major
// COCO run lengths. The first ring is the foreground shell and subsequent
// rings are treated as holes. Pixel centers are used for deterministic edge
// handling, which makes the result stable across platforms.
func PolygonToRLE(rings [][][2]float64, width, height int) (MaskData, error) {
	if width <= 0 || height <= 0 || len(rings) == 0 {
		return MaskData{}, errors.New("polygon mask dimensions and rings are required")
	}
	for _, ring := range rings {
		if len(ring) < 3 {
			return MaskData{}, errors.New("polygon ring must have at least three vertices")
		}
	}
	bits := make([]bool, width*height)
	minX, minY, maxX, maxY := width-1, height-1, 0, 0
	for _, ring := range rings {
		for _, point := range ring {
			minX = min(minX, max(0, int(math.Floor(point[0]))))
			minY = min(minY, max(0, int(math.Floor(point[1]))))
			maxX = max(maxX, min(width-1, int(math.Ceil(point[0]))))
			maxY = max(maxY, min(height-1, int(math.Ceil(point[1]))))
		}
	}
	for x := minX; x <= maxX; x++ {
		for y := minY; y <= maxY; y++ {
			inside := pointInPolygon(float64(x)+0.5, float64(y)+0.5, rings[0])
			for _, hole := range rings[1:] {
				if inside && pointInPolygon(float64(x)+0.5, float64(y)+0.5, hole) {
					inside = false
				}
			}
			bits[x*height+y] = inside
		}
	}
	runs := make([]int, 0, width+height)
	current := false
	count := 0
	area := 0
	for _, foreground := range bits {
		if foreground {
			area++
		}
		if foreground != current {
			runs = append(runs, count)
			count = 0
			current = foreground
		}
		count++
	}
	runs = append(runs, count)
	if area == 0 {
		return MaskData{}, errors.New("polygon rasterizes to an empty mask")
	}
	return MaskData{Encoding: "rle_counts", Size: [2]int{height, width}, Runs: runs}, nil
}

func pointInPolygon(x, y float64, ring [][2]float64) bool {
	inside := false
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		xi, yi := ring[i][0], ring[i][1]
		xj, yj := ring[j][0], ring[j][1]
		if (yi > y) != (yj > y) {
			crossX := (xj-xi)*(y-yi)/(yj-yi) + xi
			if x < crossX {
				inside = !inside
			}
		}
	}
	return inside
}

// DecodeCocoRLE decodes a COCO LEB128 compressed RLE ASCII string into
// uncompressed column-major run lengths starting with background 0s.
func DecodeCocoRLE(counts string) ([]int, error) {
	runs := make([]int, 0, len(counts)/2+1)
	p := 0
	for p < len(counts) {
		var x int64
		var k uint
		more := true
		for more {
			if p >= len(counts) {
				return nil, errors.New("truncated coco_rle stream")
			}
			b := int64(counts[p]) - 48
			if b < 0 || b > 63 {
				return nil, errors.New("invalid coco_rle character")
			}
			x |= (b & 0x1f) << (5 * k)
			more = (b & 0x20) != 0
			p++
			k++
			if !more && (b&0x10) != 0 {
				x |= -1 << (5 * k)
			}
			if k > 10 {
				return nil, errors.New("coco_rle varint overflow")
			}
		}
		if len(runs) > 2 {
			x += int64(runs[len(runs)-2])
		}
		if x < 0 || x > 1<<30 {
			return nil, errors.New("coco_rle run out of range")
		}
		runs = append(runs, int(x))
	}
	return runs, nil
}

// statsFromRuns computes foreground pixel area and tight bounding box [x,y,w,h]
// from column-major COCO RLE runs.
func statsFromRuns(runs []int, height, width int) (int, [4]float64) {
	area := 0
	minX, minY := width, height
	maxX, maxY := -1, -1
	pos := 0
	for i, run := range runs {
		if i%2 == 1 && run > 0 {
			area += run
			end := pos + run - 1
			x0, x1 := pos/height, end/height
			if x0 < minX {
				minX = x0
			}
			if x1 > maxX {
				maxX = x1
			}
			if x0 == x1 {
				y0, y1 := pos%height, end%height
				if y0 < minY {
					minY = y0
				}
				if y1 > maxY {
					maxY = y1
				}
			} else {
				// Spans across at least one column boundary: covers 0..height-1 in full columns,
				// plus start column [pos%height..height-1] and end column [0..end%height].
				minY = 0
				maxY = height - 1
			}
		}
		pos += run
	}
	if area == 0 || maxX < minX || maxY < minY {
		return 0, [4]float64{}
	}
	return area, [4]float64{float64(minX), float64(minY), float64(maxX - minX + 1), float64(maxY - minY + 1)}
}

// ExportItem is one reviewed image passed into the dataset exporter.
type ExportItem struct {
	Ordinal      int
	AssetFileID  string
	RelativePath string
	Width        int
	Height       int
	IsNegative   bool
	Marks        []Mark
	ReviewedBy   string
	ReviewedAt   string
}

// ExportOutputs holds generated dataset annotation artifacts ready to be
// written into managed asset storage.
type ExportOutputs struct {
	CocoJSON      []byte
	LabelMapJSON  []byte
	ReviewReceipt []byte
	MaskPNGs      map[string][]byte // relative path -> PNG bytes (when mask marks exist)
	Summary       ExportSummary
}

type ExportSummary struct {
	TotalImages    int            `json:"total_images"`
	NegativeImages int            `json:"negative_images"`
	TotalMarks     int            `json:"total_marks"`
	OriginCounts   map[string]int `json:"origin_counts"`
	GeometryCounts map[string]int `json:"geometry_counts"`
	LabelCounts    map[string]int `json:"label_counts"`
	TaskType       string         `json:"task_type"`
}

// BuildExports generates standard COCO 1.0 JSON, label_map.json, semantic index
// PNG masks (when mask annotations exist), and an immutable review_receipt.json.
func BuildExports(taskID, sourceVersionID, annotatorID, reviewerID string, spec SpecPayload, items []ExportItem) (ExportOutputs, error) {
	catIDByLabel := make(map[string]int, len(spec.Labels))
	categories := make([]map[string]any, 0, len(spec.Labels))
	labelMap := make(map[string]any, len(spec.Labels))
	for i, l := range spec.Labels {
		cid := i + 1
		catIDByLabel[l.ID] = cid
		categories = append(categories, map[string]any{
			"id": cid, "name": l.Name, "key": l.ID, "color": l.Color, "supercategory": "object",
		})
		labelMap[fmt.Sprintf("%d", cid)] = map[string]any{"id": l.ID, "name": l.Name, "color": l.Color}
	}

	cocoImages := make([]map[string]any, 0, len(items))
	cocoAnns := make([]map[string]any, 0)
	maskPNGs := map[string][]byte{}
	summary := ExportSummary{
		TotalImages:    len(items),
		OriginCounts:   map[string]int{},
		GeometryCounts: map[string]int{},
		LabelCounts:    map[string]int{},
		TaskType:       "detection",
	}

	annID := 1
	receiptItems := make([]map[string]any, 0, len(items))
	for idx, item := range items {
		imgID := idx + 1
		cocoImages = append(cocoImages, map[string]any{
			"id":        imgID,
			"file_name": item.RelativePath,
			"width":     item.Width,
			"height":    item.Height,
		})
		if item.IsNegative {
			summary.NegativeImages++
		}
		receiptItems = append(receiptItems, map[string]any{
			"asset_file_id": item.AssetFileID,
			"relative_path": item.RelativePath,
			"is_negative":   item.IsNegative,
			"mark_count":    len(item.Marks),
			"reviewed_by":   item.ReviewedBy,
			"reviewed_at":   item.ReviewedAt,
		})

		var maskCanvas *image.Gray
		for _, m := range item.Marks {
			cid, ok := catIDByLabel[m.LabelID]
			if !ok {
				return ExportOutputs{}, fmt.Errorf("unknown label_id %q in item %s", m.LabelID, item.RelativePath)
			}
			summary.TotalMarks++
			summary.OriginCounts[m.Origin]++
			summary.GeometryCounts[m.Type]++
			summary.LabelCounts[m.LabelID]++

			ann := map[string]any{
				"id":          annID,
				"image_id":    imgID,
				"category_id": cid,
				"area":        m.Area,
				"iscrowd":     0,
				"origin":      m.Origin,
			}
			if m.BBox != nil {
				ann["bbox"] = []float64{m.BBox[0], m.BBox[1], m.BBox[2], m.BBox[3]}
			}
			switch m.Type {
			case GeomBBox:
				ann["segmentation"] = []any{}
			case GeomPolygon:
				summary.TaskType = "segmentation"
				segs := make([][]float64, 0, len(m.Polygons))
				for _, ring := range m.Polygons {
					flat := make([]float64, 0, len(ring)*2)
					for _, pt := range ring {
						flat = append(flat, pt[0], pt[1])
					}
					segs = append(segs, flat)
				}
				ann["segmentation"] = segs
			case GeomMask:
				summary.TaskType = "segmentation"
				if m.Mask != nil && m.Mask.Encoding == "coco_rle" {
					ann["segmentation"] = map[string]any{
						"size":   []int{m.Mask.Size[0], m.Mask.Size[1]},
						"counts": m.Mask.Counts,
					}
					runs, err := DecodeCocoRLE(m.Mask.Counts)
					if err == nil {
						if maskCanvas == nil {
							maskCanvas = image.NewGray(image.Rect(0, 0, item.Width, item.Height))
						}
						paintRunsToGray(maskCanvas, runs, uint8(min(cid, 255)))
					}
				} else if m.Mask != nil && m.Mask.Encoding == "png_ref" {
					ann["segmentation"] = map[string]any{
						"size":       []int{m.Mask.Size[0], m.Mask.Size[1]},
						"object_key": m.Mask.ObjectKey,
						"sha256":     m.Mask.SHA256,
					}
				}
			}
			cocoAnns = append(cocoAnns, ann)
			annID++
		}
		if maskCanvas != nil {
			var pngBuf bytes.Buffer
			if err := png.Encode(&pngBuf, maskCanvas); err != nil {
				return ExportOutputs{}, err
			}
			stem := strings.TrimSuffix(item.RelativePath, extOf(item.RelativePath))
			maskPNGs["annotations/masks/"+stem+"_mask.png"] = pngBuf.Bytes()
		}
	}

	cocoDoc := map[string]any{
		"info": map[string]any{
			"description": "Multica Built-in Annotation Export",
			"version":     spec.SpecVersion,
			"task_id":     taskID,
		},
		"images":      cocoImages,
		"annotations": cocoAnns,
		"categories":  categories,
	}
	cocoJSON, err := json.MarshalIndent(cocoDoc, "", "  ")
	if err != nil {
		return ExportOutputs{}, err
	}
	labelMapJSON, err := json.MarshalIndent(labelMap, "", "  ")
	if err != nil {
		return ExportOutputs{}, err
	}
	receiptDoc := map[string]any{
		"task_id":           taskID,
		"source_version_id": sourceVersionID,
		"annotator_id":      annotatorID,
		"reviewer_id":       reviewerID,
		"spec_version":      spec.SpecVersion,
		"summary":           summary,
		"items":             receiptItems,
	}
	reviewReceipt, err := json.MarshalIndent(receiptDoc, "", "  ")
	if err != nil {
		return ExportOutputs{}, err
	}

	return ExportOutputs{
		CocoJSON:      cocoJSON,
		LabelMapJSON:  labelMapJSON,
		ReviewReceipt: reviewReceipt,
		MaskPNGs:      maskPNGs,
		Summary:       summary,
	}, nil
}

func paintRunsToGray(img *image.Gray, runs []int, classVal uint8) {
	h := img.Bounds().Dy()
	pos := 0
	for i, run := range runs {
		if i%2 == 1 {
			for k := range run {
				p := pos + k
				x := p / h
				y := p % h
				img.SetGray(x, y, color.Gray{Y: classVal})
			}
		}
		pos += run
	}
}

func extOf(p string) string {
	for i := len(p) - 1; i >= 0 && p[i] != '/'; i-- {
		if p[i] == '.' {
			return p[i:]
		}
	}
	return ""
}
