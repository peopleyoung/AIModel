package annotation

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// YOLOLabelFile is one deterministic YOLO label artifact rendered from a COCO
// image and its annotations.
type YOLOLabelFile struct {
	RelativePath string
	Data         []byte
}

// CocoYOLOLabelFiles converts every COCO image to a YOLO label file while
// sharing category ordering and mask handling between ZIP export and training
// dataset derivation. Negative images produce zero-byte label files.
func CocoYOLOLabelFiles(doc CocoDoc, segmentation bool, maskLoader func(objectKey string) ([]byte, error)) ([]YOLOLabelFile, []ExportWarning, error) {
	categories := SortedCategories(doc)
	catIdx := make(map[int]int, len(categories))
	for index, category := range categories {
		catIdx[category.ID] = index
	}
	annotations := GroupAnnotationsByImage(doc)
	files := make([]YOLOLabelFile, 0, len(doc.Images))
	warnings := make([]ExportWarning, 0)
	for _, image := range doc.Images {
		stem := ImageStem(image.FileName)
		if stem == "" {
			return nil, nil, fmt.Errorf("COCO image %d has an invalid filename", image.ID)
		}
		var data bytes.Buffer
		if segmentation {
			imageWarnings, err := WriteYOLOSegLabel(&data, image, annotations[image.ID], catIdx, maskLoader)
			if err != nil {
				return nil, nil, err
			}
			warnings = append(warnings, imageWarnings...)
		} else if err := WriteYOLODetectionLabel(&data, image, annotations[image.ID], catIdx); err != nil {
			return nil, nil, err
		}
		files = append(files, YOLOLabelFile{RelativePath: "labels/" + stem + ".txt", Data: append([]byte(nil), data.Bytes()...)})
	}
	return files, warnings, nil
}

// WriteYOLODetectionLabel writes a YOLO detection label file (`cls cx cy w h`,
// normalized to [0,1] with 6 decimal places). Negative images produce an empty
// file.
func WriteYOLODetectionLabel(w io.Writer, img CocoImage, anns []CocoAnnotation, catIdx map[int]int) error {
	if img.Width <= 0 || img.Height <= 0 {
		return fmt.Errorf("invalid image dimensions %dx%d", img.Width, img.Height)
	}
	invW := 1.0 / float64(img.Width)
	invH := 1.0 / float64(img.Height)

	var b strings.Builder
	for _, ann := range anns {
		cls, ok := catIdx[ann.CategoryID]
		if !ok {
			continue
		}
		box, ok := ResolvedBBox(ann, img.Width, img.Height)
		if !ok {
			continue
		}
		x0 := clamp01(box[0] * invW)
		y0 := clamp01(box[1] * invH)
		x1 := clamp01((box[0] + box[2]) * invW)
		y1 := clamp01((box[1] + box[3]) * invH)
		bw := x1 - x0
		bh := y1 - y0
		if bw <= 0 || bh <= 0 {
			continue
		}
		cx := (x0 + x1) * 0.5
		cy := (y0 + y1) * 0.5
		fmt.Fprintf(&b, "%d %s %s %s %s\n", cls, formatFloat6(cx), formatFloat6(cy), formatFloat6(bw), formatFloat6(bh))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteYOLOSegLabel writes a YOLO instance-segmentation label file
// (`cls x1 y1 x2 y2 ...`, normalized to [0,1] with 6 decimal places).
//   - BBox marks emit their 4 rectangle corners.
//   - Multi-segment polygons are bridged into a single ring via MergeMultiSegment.
//   - Masks (compressed/uncompressed RLE or external PNG via maskLoader) extract
//     outer contours with Moore tracing + Douglas-Peucker simplification.
//   - Interior holes and degenerate masks (falling back to bbox) emit warnings.
func WriteYOLOSegLabel(
	w io.Writer,
	img CocoImage,
	anns []CocoAnnotation,
	catIdx map[int]int,
	maskLoader func(objectKey string) ([]byte, error),
) ([]ExportWarning, error) {
	if img.Width <= 0 || img.Height <= 0 {
		return nil, fmt.Errorf("invalid image dimensions %dx%d", img.Width, img.Height)
	}
	invW := 1.0 / float64(img.Width)
	invH := 1.0 / float64(img.Height)

	var warnings []ExportWarning
	var b strings.Builder

	for _, ann := range anns {
		cls, ok := catIdx[ann.CategoryID]
		if !ok {
			continue
		}

		var pts [][2]float64
		switch ann.Segmentation.Kind {
		case "polygon":
			segs := make([][][2]float64, 0, len(ann.Segmentation.Polygons))
			for _, flat := range ann.Segmentation.Polygons {
				if len(flat) < 6 {
					continue
				}
				ring := make([][2]float64, 0, len(flat)/2)
				for i := 0; i+1 < len(flat); i += 2 {
					ring = append(ring, [2]float64{flat[i], flat[i+1]})
				}
				if len(ring) >= 3 {
					segs = append(segs, ring)
				}
			}
			if len(segs) > 0 {
				pts = MergeMultiSegment(segs)
			}
			if len(pts) < 3 {
				if box, ok := ResolvedBBox(ann, img.Width, img.Height); ok {
					pts = bboxCorners(box)
					warnings = append(warnings, ExportWarning{
						AnnotationID: ann.ID,
						ImageID:      img.ID,
						RelativePath: CleanRelativePath(img.FileName),
						Code:         "degenerate_polygon_fallback_bbox",
						Message:      "polygon had fewer than 3 valid vertices; exported bounding box corners instead",
					})
				}
			}

		case "rle_compressed", "rle_counts":
			mh, mw, runs, ok, err := DecodeMaskRuns(ann.Segmentation)
			if err == nil && ok {
				grid := MaskToBinaryGrid(mh, mw, runs)
				contours, hasHoles := ExtractMaskContours(grid, mw, mh)
				if hasHoles {
					warnings = append(warnings, ExportWarning{
						AnnotationID: ann.ID,
						ImageID:      img.ID,
						RelativePath: CleanRelativePath(img.FileName),
						Code:         "mask_holes_omitted",
						Message:      "YOLO-seg does not support mask holes; exported outer contour only",
					})
				}
				if len(contours) > 0 {
					pts = MergeMultiSegment(contours)
				}
			}
			if len(pts) < 3 {
				if box, ok := ResolvedBBox(ann, img.Width, img.Height); ok {
					pts = bboxCorners(box)
					warnings = append(warnings, ExportWarning{
						AnnotationID: ann.ID,
						ImageID:      img.ID,
						RelativePath: CleanRelativePath(img.FileName),
						Code:         "degenerate_mask_fallback_bbox",
						Message:      "mask produced fewer than 3 contour vertices; exported bounding box corners instead",
					})
				}
			}

		case "png_ref":
			if maskLoader != nil && ann.Segmentation.ObjectKey != "" {
				raw, err := maskLoader(ann.Segmentation.ObjectKey)
				if err == nil {
					grid, mw, mh, err := DecodePNGMaskToBinaryGrid(raw)
					if err == nil {
						contours, hasHoles := ExtractMaskContours(grid, mw, mh)
						if hasHoles {
							warnings = append(warnings, ExportWarning{
								AnnotationID: ann.ID,
								ImageID:      img.ID,
								RelativePath: CleanRelativePath(img.FileName),
								Code:         "mask_holes_omitted",
								Message:      "YOLO-seg does not support mask holes; exported outer contour only",
							})
						}
						if len(contours) > 0 {
							pts = MergeMultiSegment(contours)
						}
					}
				}
			}
			if len(pts) < 3 {
				if box, ok := ResolvedBBox(ann, img.Width, img.Height); ok {
					pts = bboxCorners(box)
					warnings = append(warnings, ExportWarning{
						AnnotationID: ann.ID,
						ImageID:      img.ID,
						RelativePath: CleanRelativePath(img.FileName),
						Code:         "degenerate_mask_fallback_bbox",
						Message:      "external PNG mask could not be vectorized to >=3 vertices; exported bounding box corners instead",
					})
				}
			}

		default:
			// BBox-only annotation: emit the 4 corners of the rectangle.
			if box, ok := ResolvedBBox(ann, img.Width, img.Height); ok {
				pts = bboxCorners(box)
			}
		}

		if len(pts) < 3 {
			continue
		}
		fmt.Fprintf(&b, "%d", cls)
		for _, pt := range pts {
			b.WriteByte(' ')
			b.WriteString(formatFloat6(pt[0] * invW))
			b.WriteByte(' ')
			b.WriteString(formatFloat6(pt[1] * invH))
		}
		b.WriteByte('\n')
	}

	_, err := io.WriteString(w, b.String())
	return warnings, err
}

// WriteYOLODataYAML serializes Ultralytics-compatible data.yaml using yaml.v3
// so special characters in class names (colons, quotes, unicode) are safely
// escaped.
func WriteYOLODataYAML(w io.Writer, categories []CocoCategory) error {
	namesNode := &yaml.Node{Kind: yaml.MappingNode}
	for i, c := range categories {
		namesNode.Content = append(namesNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", i)},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: c.Name},
		)
	}
	root := &yaml.Node{
		Kind: yaml.MappingNode,
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "path"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "."},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "train"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "images"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "val"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "images"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "nc"},
			{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", len(categories))},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "names"},
			namesNode,
		},
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return err
	}
	return enc.Close()
}

// YOLOSplitDataYAMLInput describes the paths generated by the control plane.
// Paths are relative to path and are never inferred from a hard-coded images
// directory. Manifest can name a split manifest consumed by the trainer.
type YOLOSplitDataYAMLInput struct {
	Path     string
	Train    string
	Val      string
	Test     string
	Manifest string
}

// WriteYOLOSplitDataYAML writes a split-aware Ultralytics data.yaml. An empty
// or dot Path is omitted so Ultralytics resolves dataset paths beside the YAML
// file. Explicit relative Path values are retained. The third argument accepts
// YOLOSplitDataYAMLInput. For callers that already have three paths, it also
// accepts train as the third argument and val/test as the optional fourth and
// fifth arguments. This keeps the export helper convenient for both
// control-plane code and small tools while preserving the old helper.
func WriteYOLOSplitDataYAML(w io.Writer, categories []CocoCategory, input any, extra ...string) error {
	spec := YOLOSplitDataYAMLInput{}
	switch value := input.(type) {
	case YOLOSplitDataYAMLInput:
		spec = value
	case *YOLOSplitDataYAMLInput:
		if value == nil {
			return fmt.Errorf("split data yaml input is nil")
		}
		spec = *value
	case string:
		spec.Train = value
		if len(extra) > 0 {
			spec.Val = extra[0]
		}
		if len(extra) > 1 {
			spec.Test = extra[1]
		}
	default:
		return fmt.Errorf("unsupported split data yaml input %T", input)
	}
	spec.Path = strings.TrimSpace(spec.Path)
	if spec.Path == "." {
		spec.Path = ""
	}
	for name, value := range map[string]string{"path": spec.Path, "train": spec.Train, "val": spec.Val, "test": spec.Test, "manifest": spec.Manifest} {
		if value == "" || value == "." {
			continue
		}
		if strings.HasPrefix(value, "/") || strings.Contains(value, "\\") || strings.Contains(value, "\x00") || strings.Contains(value, "..") {
			return fmt.Errorf("invalid %s split path", name)
		}
	}
	if spec.Train == "" || spec.Val == "" {
		return fmt.Errorf("train and val split paths are required")
	}
	namesNode := &yaml.Node{Kind: yaml.MappingNode}
	for i, c := range categories {
		namesNode.Content = append(namesNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", i)},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: c.Name},
		)
	}
	content := []*yaml.Node{}
	if spec.Path != "" {
		content = append(content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "path"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.Path},
		)
	}
	content = append(content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "train"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.Train},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "val"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.Val},
	)
	if spec.Test != "" {
		content = append(content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "test"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.Test},
		)
	}
	if spec.Manifest != "" {
		content = append(content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "split_manifest"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.Manifest},
		)
	}
	content = append(content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "nc"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", len(categories))},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "names"}, namesNode,
	)
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(&yaml.Node{Kind: yaml.MappingNode, Content: content}); err != nil {
		return err
	}
	return enc.Close()
}

func bboxCorners(box [4]float64) [][2]float64 {
	x0, y0 := box[0], box[1]
	x1, y1 := box[0]+box[2], box[1]+box[3]
	return [][2]float64{
		{x0, y0},
		{x1, y0},
		{x1, y1},
		{x0, y1},
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
