package annotation

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path"
	"strings"
)

type vocAnnotation struct {
	XMLName   xml.Name    `xml:"annotation"`
	Folder    string      `xml:"folder"`
	Filename  string      `xml:"filename"`
	Path      string      `xml:"path"`
	Source    vocSource   `xml:"source"`
	Size      vocSize     `xml:"size"`
	Segmented int         `xml:"segmented"`
	Objects   []vocObject `xml:"object"`
}

type vocSource struct {
	Database string `xml:"database"`
}

type vocSize struct {
	Width  int `xml:"width"`
	Height int `xml:"height"`
	Depth  int `xml:"depth"`
}

type vocObject struct {
	Name      string    `xml:"name"`
	Pose      string    `xml:"pose"`
	Truncated int       `xml:"truncated"`
	Difficult int       `xml:"difficult"`
	BndBox    vocBndBox `xml:"bndbox"`
}

type vocBndBox struct {
	XMin int `xml:"xmin"`
	YMin int `xml:"ymin"`
	XMax int `xml:"xmax"`
	YMax int `xml:"ymax"`
}

// WriteVOCAnnotationXML writes a Pascal VOC XML annotation file for a single
// image. Coordinates use VOC's 1-based integer pixel convention clamped to
// [1, width] x [1, height]. Negative images emit an XML document with no
// <object> elements.
func WriteVOCAnnotationXML(w io.Writer, img CocoImage, anns []CocoAnnotation, catNames map[int]string) error {
	clean := CleanRelativePath(img.FileName)
	dir := path.Dir(clean)
	if dir == "." {
		dir = ""
	}
	doc := vocAnnotation{
		Folder:    dir,
		Filename:  path.Base(clean),
		Path:      clean,
		Source:    vocSource{Database: "Multica"},
		Size:      vocSize{Width: img.Width, Height: img.Height, Depth: 3},
		Segmented: 0,
	}

	for _, ann := range anns {
		name, ok := catNames[ann.CategoryID]
		if !ok {
			continue
		}
		box, ok := ResolvedBBox(ann, img.Width, img.Height)
		if !ok {
			continue
		}
		xmin := int(math.Round(box[0])) + 1
		ymin := int(math.Round(box[1])) + 1
		xmax := int(math.Round(box[0] + box[2]))
		ymax := int(math.Round(box[1] + box[3]))

		xmin = clampInt(xmin, 1, img.Width)
		ymin = clampInt(ymin, 1, img.Height)
		xmax = clampInt(xmax, xmin, img.Width)
		ymax = clampInt(ymax, ymin, img.Height)

		doc.Objects = append(doc.Objects, vocObject{
			Name:      name,
			Pose:      "Unspecified",
			Truncated: 0,
			Difficult: 0,
			BndBox: vocBndBox{
				XMin: xmin,
				YMin: ymin,
				XMax: xmax,
				YMax: ymax,
			},
		})
	}

	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

// WriteVOCImageSet writes ImageSets/Main/default.txt with one image stem per line.
func WriteVOCImageSet(w io.Writer, images []CocoImage) error {
	var b strings.Builder
	for _, img := range images {
		b.WriteString(ImageStem(img.FileName))
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteLabelsTxt writes one category name per line in ascending category ID order.
func WriteLabelsTxt(w io.Writer, categories []CocoCategory) error {
	var b strings.Builder
	for _, c := range categories {
		b.WriteString(c.Name)
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func formatFloat6(v float64) string {
	if v < 0 {
		v = 0
	} else if v > 1 {
		v = 1
	}
	return fmt.Sprintf("%.6f", v)
}
