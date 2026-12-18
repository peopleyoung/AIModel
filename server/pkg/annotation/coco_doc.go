package annotation

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
)

// ConverterVersion is recorded in MANIFEST.json and bumped whenever
// deterministic VOC/YOLO conversion or contour extraction changes.
const ConverterVersion = "1"

const (
	FormatCOCO    = "coco"
	FormatVOC     = "voc"
	FormatYOLO    = "yolo"
	FormatYOLOSeg = "yolo_seg"
)

// IsValidExportFormat reports whether format is one of the supported dataset
// download formats.
func IsValidExportFormat(format string) bool {
	switch format {
	case FormatCOCO, FormatVOC, FormatYOLO, FormatYOLOSeg:
		return true
	default:
		return false
	}
}

// ExportWarning records a non-fatal conversion fallback or lossy translation
// surfaced in MANIFEST.json.
type ExportWarning struct {
	AnnotationID int    `json:"annotation_id,omitempty"`
	ImageID      int    `json:"image_id,omitempty"`
	RelativePath string `json:"relative_path,omitempty"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

// StemConflict reports two or more images in a dataset whose relative paths
// collapse to the same extensionless stem in VOC/YOLO layouts.
type StemConflict struct {
	Stem  string   `json:"stem"`
	Paths []string `json:"paths"`
}

// CocoDoc is the strongly typed representation of annotations/coco.json.
type CocoDoc struct {
	Info        CocoInfo         `json:"info"`
	Images      []CocoImage      `json:"images"`
	Annotations []CocoAnnotation `json:"annotations"`
	Categories  []CocoCategory   `json:"categories"`
}

type CocoInfo struct {
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
}

type CocoImage struct {
	ID       int    `json:"id"`
	FileName string `json:"file_name"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

type CocoCategory struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	Key           string `json:"key,omitempty"`
	Color         string `json:"color,omitempty"`
	Supercategory string `json:"supercategory,omitempty"`
}

type CocoAnnotation struct {
	ID           int              `json:"id"`
	ImageID      int              `json:"image_id"`
	CategoryID   int              `json:"category_id"`
	BBox         []float64        `json:"bbox,omitempty"`
	Area         float64          `json:"area,omitempty"`
	IsCrowd      int              `json:"iscrowd,omitempty"`
	Origin       string           `json:"origin,omitempty"`
	Segmentation CocoSegmentation `json:"segmentation,omitempty"`
}

// CocoSegmentation holds one of COCO's segmentation encodings: polygon rings,
// compressed RLE string, uncompressed RLE run counts, or an external PNG mask ref.
type CocoSegmentation struct {
	Kind       string      // "" | "polygon" | "rle_compressed" | "rle_counts" | "png_ref"
	Polygons   [][]float64 // flat [x0,y0,x1,y1,...] rings
	Size       [2]int      // [height, width]
	CountsStr  string
	CountsRuns []int
	ObjectKey  string
	SHA256     string
}

func (s *CocoSegmentation) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = CocoSegmentation{}
		return nil
	}
	if trimmed[0] == '[' {
		var polys [][]float64
		if err := json.Unmarshal(data, &polys); err != nil {
			return fmt.Errorf("invalid polygon segmentation: %w", err)
		}
		if len(polys) == 0 {
			*s = CocoSegmentation{}
			return nil
		}
		*s = CocoSegmentation{Kind: "polygon", Polygons: polys}
		return nil
	}
	if trimmed[0] == '{' {
		var raw struct {
			Size      []int           `json:"size"`
			Counts    json.RawMessage `json:"counts"`
			ObjectKey string          `json:"object_key"`
			SHA256    string          `json:"sha256"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("invalid rle segmentation: %w", err)
		}
		var sz [2]int
		if len(raw.Size) == 2 {
			sz = [2]int{raw.Size[0], raw.Size[1]}
		}
		if raw.ObjectKey != "" {
			*s = CocoSegmentation{
				Kind:      "png_ref",
				Size:      sz,
				ObjectKey: raw.ObjectKey,
				SHA256:    raw.SHA256,
			}
			return nil
		}
		cTrim := strings.TrimSpace(string(raw.Counts))
		if len(cTrim) > 0 && cTrim[0] == '"' {
			var cs string
			if err := json.Unmarshal(raw.Counts, &cs); err != nil {
				return fmt.Errorf("invalid compressed rle counts: %w", err)
			}
			*s = CocoSegmentation{
				Kind:      "rle_compressed",
				Size:      sz,
				CountsStr: cs,
			}
			return nil
		}
		if len(cTrim) > 0 && cTrim[0] == '[' {
			var runs []int
			if err := json.Unmarshal(raw.Counts, &runs); err != nil {
				return fmt.Errorf("invalid uncompressed rle counts: %w", err)
			}
			*s = CocoSegmentation{
				Kind:       "rle_counts",
				Size:       sz,
				CountsRuns: runs,
			}
			return nil
		}
		return errors.New("unsupported segmentation object")
	}
	return errors.New("unsupported segmentation json value")
}

// MarshalJSON encodes CocoSegmentation back into standard COCO 1.0 JSON format.
func (s CocoSegmentation) MarshalJSON() ([]byte, error) {
	switch s.Kind {
	case "":
		return []byte("[]"), nil
	case "polygon":
		if len(s.Polygons) == 0 {
			return []byte("[]"), nil
		}
		return json.Marshal(s.Polygons)
	case "rle_compressed":
		return json.Marshal(map[string]any{
			"size":   []int{s.Size[0], s.Size[1]},
			"counts": s.CountsStr,
		})
	case "rle_counts":
		return json.Marshal(map[string]any{
			"size":   []int{s.Size[0], s.Size[1]},
			"counts": s.CountsRuns,
		})
	case "png_ref":
		return json.Marshal(map[string]any{
			"size":       []int{s.Size[0], s.Size[1]},
			"object_key": s.ObjectKey,
			"sha256":     s.SHA256,
		})
	default:
		return []byte("[]"), nil
	}
}

// ParseCocoDoc parses and validates a COCO 1.0 JSON document.
func ParseCocoDoc(raw []byte) (CocoDoc, error) {
	var doc CocoDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return CocoDoc{}, fmt.Errorf("parse coco.json: %w", err)
	}
	if len(doc.Images) == 0 {
		return CocoDoc{}, errors.New("coco.json contains no images")
	}
	seenImg := make(map[int]bool, len(doc.Images))
	for _, img := range doc.Images {
		if img.FileName == "" || img.Width <= 0 || img.Height <= 0 {
			return CocoDoc{}, fmt.Errorf("invalid coco image entry id=%d", img.ID)
		}
		if seenImg[img.ID] {
			return CocoDoc{}, fmt.Errorf("duplicate coco image id=%d", img.ID)
		}
		seenImg[img.ID] = true
	}
	seenCat := make(map[int]bool, len(doc.Categories))
	for _, c := range doc.Categories {
		if c.Name == "" {
			return CocoDoc{}, fmt.Errorf("empty category name for id=%d", c.ID)
		}
		if seenCat[c.ID] {
			return CocoDoc{}, fmt.Errorf("duplicate category id=%d", c.ID)
		}
		seenCat[c.ID] = true
	}
	return doc, nil
}

// SortedCategories returns a copy of doc.Categories sorted by ascending ID.
func SortedCategories(doc CocoDoc) []CocoCategory {
	cats := slices.Clone(doc.Categories)
	slices.SortFunc(cats, func(a, b CocoCategory) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return cats
}

// CleanRelativePath normalizes a dataset relative path to slash-separated form
// without leading slashes.
func CleanRelativePath(rel string) string {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	rel = path.Clean(rel)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "." {
		return ""
	}
	return rel
}

// ImageStem strips the final extension from a cleaned relative path while
// preserving directory hierarchy.
func ImageStem(relPath string) string {
	clean := CleanRelativePath(relPath)
	ext := extOf(clean)
	return strings.TrimSuffix(clean, ext)
}

// CheckStemConflicts detects images whose paths collapse to the same
// extensionless stem (e.g. "dir/a.jpg" and "dir/a.png").
func CheckStemConflicts(doc CocoDoc) []StemConflict {
	byStem := make(map[string][]string, len(doc.Images))
	for _, img := range doc.Images {
		stem := ImageStem(img.FileName)
		byStem[stem] = append(byStem[stem], CleanRelativePath(img.FileName))
	}
	var conflicts []StemConflict
	for stem, paths := range byStem {
		if len(paths) > 1 {
			slices.Sort(paths)
			conflicts = append(conflicts, StemConflict{Stem: stem, Paths: paths})
		}
	}
	slices.SortFunc(conflicts, func(a, b StemConflict) int {
		return strings.Compare(a.Stem, b.Stem)
	})
	return conflicts
}

// CocoHasSegmentation reports whether any annotation carries polygon or mask
// segmentation data.
func CocoHasSegmentation(doc CocoDoc) bool {
	for _, ann := range doc.Annotations {
		if ann.Segmentation.Kind != "" {
			return true
		}
	}
	return false
}

// ResolvedBBox returns [x, y, w, h] for an annotation, falling back to
// polygon or RLE bounds if the explicit bbox is absent.
func ResolvedBBox(ann CocoAnnotation, imgW, imgH int) ([4]float64, bool) {
	if len(ann.BBox) == 4 && !math.IsNaN(ann.BBox[0]) && !math.IsNaN(ann.BBox[1]) && ann.BBox[2] > 0 && ann.BBox[3] > 0 {
		return [4]float64{ann.BBox[0], ann.BBox[1], ann.BBox[2], ann.BBox[3]}, true
	}
	switch ann.Segmentation.Kind {
	case "polygon":
		minX, minY := math.Inf(1), math.Inf(1)
		maxX, maxY := math.Inf(-1), math.Inf(-1)
		valid := false
		for _, ring := range ann.Segmentation.Polygons {
			for i := 0; i+1 < len(ring); i += 2 {
				x, y := ring[i], ring[i+1]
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
				valid = true
			}
		}
		if valid && maxX > minX && maxY > minY {
			return [4]float64{minX, minY, maxX - minX, maxY - minY}, true
		}
	case "rle_compressed", "rle_counts":
		h, w, runs, ok, err := DecodeMaskRuns(ann.Segmentation)
		if err == nil && ok && h > 0 && w > 0 {
			area, box := statsFromRuns(runs, h, w)
			if area > 0 {
				return box, true
			}
		}
	}
	_ = imgW
	_ = imgH
	return [4]float64{}, false
}

// GroupAnnotationsByImage groups annotations by image_id preserving order.
func GroupAnnotationsByImage(doc CocoDoc) map[int][]CocoAnnotation {
	out := make(map[int][]CocoAnnotation, len(doc.Images))
	for _, ann := range doc.Annotations {
		out[ann.ImageID] = append(out[ann.ImageID], ann)
	}
	return out
}
