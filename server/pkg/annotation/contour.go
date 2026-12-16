package annotation

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"math"
)

const (
	// MinContourArea discards connected components smaller than 4 pixels when
	// converting binary masks into YOLO-seg contours.
	MinContourArea = 4
	// ContourEpsilonPx is the Douglas-Peucker simplification tolerance in pixels.
	ContourEpsilonPx = 1.0
)

// DecodeMaskRuns decodes compressed or uncompressed COCO RLE segmentation into
// validated column-major run lengths.
func DecodeMaskRuns(seg CocoSegmentation) (height, width int, runs []int, ok bool, err error) {
	switch seg.Kind {
	case "rle_compressed":
		height, width = seg.Size[0], seg.Size[1]
		if height <= 0 || width <= 0 {
			return 0, 0, nil, false, errors.New("invalid rle mask dimensions")
		}
		decoded, err := DecodeCocoRLE(seg.CountsStr)
		if err != nil {
			return 0, 0, nil, false, err
		}
		validated, err := validateRuns(decoded, height*width)
		if err != nil {
			return 0, 0, nil, false, err
		}
		return height, width, validated, true, nil
	case "rle_counts":
		height, width = seg.Size[0], seg.Size[1]
		if height <= 0 || width <= 0 {
			return 0, 0, nil, false, errors.New("invalid rle mask dimensions")
		}
		validated, err := validateRuns(seg.CountsRuns, height*width)
		if err != nil {
			return 0, 0, nil, false, err
		}
		return height, width, validated, true, nil
	default:
		return 0, 0, nil, false, nil
	}
}

// MaskToBinaryGrid expands column-major COCO RLE runs into a row-major boolean
// pixel grid of length width*height.
func MaskToBinaryGrid(height, width int, runs []int) []bool {
	grid := make([]bool, width*height)
	pos := 0
	for i, run := range runs {
		if i%2 == 1 {
			for k := 0; k < run; k++ {
				p := pos + k
				x := p / height
				y := p % height
				if x >= 0 && x < width && y >= 0 && y < height {
					grid[y*width+x] = true
				}
			}
		}
		pos += run
	}
	return grid
}

// DecodePNGMaskToBinaryGrid decodes a PNG mask (treating any non-zero luminance
// or alpha-weighted pixel as foreground) into a row-major boolean grid.
func DecodePNGMaskToBinaryGrid(raw []byte) (grid []bool, width, height int, err error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode mask png: %w", err)
	}
	b := img.Bounds()
	width, height = b.Dx(), b.Dy()
	if width <= 0 || height <= 0 {
		return nil, 0, 0, errors.New("empty mask png")
	}
	grid = make([]bool, width*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if r > 0 || g > 0 || bl > 0 {
				grid[y*width+x] = true
			}
		}
	}
	return grid, width, height, nil
}

type pixelPt struct {
	x, y int
}

// Clockwise Moore 8-neighborhood starting at West: W, NW, N, NE, E, SE, S, SW.
var mooreDirs = [8]pixelPt{
	{-1, 0},  // 0: W
	{-1, -1}, // 1: NW
	{0, -1},  // 2: N
	{1, -1},  // 3: NE
	{1, 0},   // 4: E
	{1, 1},   // 5: SE
	{0, 1},   // 6: S
	{-1, 1},  // 7: SW
}

// ExtractMaskContours finds 8-connected foreground components in grid, discards
// components with area < MinContourArea, extracts each outer contour via
// Moore-neighbor tracing (Jacob's stopping criterion), simplifies it with
// Douglas-Peucker (ContourEpsilonPx), and reports whether any retained
// component contains an interior hole.
func ExtractMaskContours(grid []bool, width, height int) ([][][2]float64, bool) {
	if width <= 0 || height <= 0 || len(grid) < width*height {
		return nil, false
	}

	comp := make([]int32, width*height)
	var nextID int32 = 1
	var contours [][][2]float64
	hasHoles := false
	queue := make([]pixelPt, 0, 256)

	for sy := 0; sy < height; sy++ {
		for sx := 0; sx < width; sx++ {
			idx := sy*width + sx
			if !grid[idx] || comp[idx] != 0 {
				continue
			}
			id := nextID
			nextID++

			// 8-connected flood fill to label this component and track its bbox.
			comp[idx] = id
			queue = append(queue[:0], pixelPt{sx, sy})
			area := 0
			minX, maxX := sx, sx
			minY, maxY := sy, sy

			for len(queue) > 0 {
				p := queue[0]
				queue = queue[1:]
				area++
				if p.x < minX {
					minX = p.x
				}
				if p.x > maxX {
					maxX = p.x
				}
				if p.y < minY {
					minY = p.y
				}
				if p.y > maxY {
					maxY = p.y
				}
				for _, d := range mooreDirs {
					nx, ny := p.x+d.x, p.y+d.y
					if nx < 0 || nx >= width || ny < 0 || ny >= height {
						continue
					}
					nIdx := ny*width + nx
					if grid[nIdx] && comp[nIdx] == 0 {
						comp[nIdx] = id
						queue = append(queue, pixelPt{nx, ny})
					}
				}
			}

			if area < MinContourArea {
				continue
			}

			if componentHasHole(comp, width, height, id, minX, minY, maxX, maxY) {
				hasHoles = true
			}

			raw := mooreTraceComponent(comp, width, height, id, pixelPt{sx, sy}, area)
			simplified := simplifyClosedPolygon(raw, ContourEpsilonPx)
			if len(simplified) >= 3 && polygonAreaAbs(simplified) > 0 {
				contours = append(contours, simplified)
			}
		}
	}

	return contours, hasHoles
}

// componentHasHole checks whether any non-component pixel inside the
// component's bounding box cannot reach the exterior via 4-connected steps.
func componentHasHole(comp []int32, width, height int, id int32, minX, minY, maxX, maxY int) bool {
	if maxX-minX < 2 || maxY-minY < 2 {
		return false
	}
	// Pad bounding box by 1 pixel on each side so the exterior border is always
	// connected even when the component touches the image edges.
	bw := (maxX - minX + 1) + 2
	bh := (maxY - minY + 1) + 2
	visited := make([]bool, bw*bh)
	q := make([]pixelPt, 0, bw*2+bh*2)
	push := func(bx, by int) {
		i := by*bw + bx
		if !visited[i] {
			visited[i] = true
			q = append(q, pixelPt{bx, by})
		}
	}
	for bx := 0; bx < bw; bx++ {
		push(bx, 0)
		push(bx, bh-1)
	}
	for by := 1; by < bh-1; by++ {
		push(0, by)
		push(bw-1, by)
	}
	cardinal := [4]pixelPt{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	for len(q) > 0 {
		p := q[0]
		q = q[1:]
		for _, d := range cardinal {
			nx, ny := p.x+d.x, p.y+d.y
			if nx < 0 || nx >= bw || ny < 0 || ny >= bh {
				continue
			}
			ni := ny*bw + nx
			if visited[ni] {
				continue
			}
			ix := minX + nx - 1
			iy := minY + ny - 1
			if ix >= 0 && ix < width && iy >= 0 && iy < height && comp[iy*width+ix] == id {
				continue
			}
			visited[ni] = true
			q = append(q, pixelPt{nx, ny})
		}
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			if comp[y*width+x] == id {
				continue
			}
			bx, by := x-minX+1, y-minY+1
			if !visited[by*bw+bx] {
				return true
			}
		}
	}
	return false
}

// mooreTraceComponent traces the outer boundary of a single labeled connected
// component starting at its topmost-leftmost pixel using Moore-neighbor
// tracing and Jacob's stopping criterion.
func mooreTraceComponent(comp []int32, width, height int, id int32, start pixelPt, area int) [][2]float64 {
	inComp := func(x, y int) bool {
		return x >= 0 && x < width && y >= 0 && y < height && comp[y*width+x] == id
	}

	boundary := make([][2]float64, 0, 64)
	boundary = append(boundary, [2]float64{float64(start.x), float64(start.y)})

	cur := start
	backDir := 0 // West of topmost-leftmost pixel is guaranteed outside the component.
	var firstNext pixelPt
	hasFirstNext := false
	maxSteps := area*8 + 16

	for step := 0; step < maxSteps; step++ {
		found := false
		var next pixelPt
		var hitIdx int
		for k := 1; k <= 8; k++ {
			idx := (backDir + k) % 8
			nx, ny := cur.x+mooreDirs[idx].x, cur.y+mooreDirs[idx].y
			if inComp(nx, ny) {
				next = pixelPt{nx, ny}
				hitIdx = idx
				found = true
				break
			}
		}
		if !found {
			break
		}
		if !hasFirstNext {
			firstNext = next
			hasFirstNext = true
		} else if cur == start && next == firstNext {
			// Jacob's stopping criterion: re-traversing the initial directed edge.
			break
		}
		if next != start {
			boundary = append(boundary, [2]float64{float64(next.x), float64(next.y)})
		}
		// Direction of the immediately preceding background pixel relative to next.
		backDir = (((hitIdx + 6) / 2) * 2) % 8
		cur = next
	}

	return boundary
}

// simplifyClosedPolygon simplifies a closed polygon ring using Douglas-Peucker.
func simplifyClosedPolygon(pts [][2]float64, eps float64) [][2]float64 {
	pts = dedupConsecutivePoints(pts)
	if len(pts) <= 3 {
		return pts
	}
	// Split the closed ring at the vertex farthest from pts[0] so simplification
	// does not depend heavily on the arbitrary start vertex.
	farIdx := 1
	maxDist2 := -1.0
	for i := 1; i < len(pts); i++ {
		dx := pts[i][0] - pts[0][0]
		dy := pts[i][1] - pts[0][1]
		d2 := dx*dx + dy*dy
		if d2 > maxDist2 {
			maxDist2 = d2
			farIdx = i
		}
	}
	chain1 := pts[:farIdx+1]
	chain2 := make([][2]float64, 0, len(pts)-farIdx+1)
	chain2 = append(chain2, pts[farIdx:]...)
	chain2 = append(chain2, pts[0])

	s1 := douglasPeucker(chain1, eps)
	s2 := douglasPeucker(chain2, eps)

	merged := make([][2]float64, 0, len(s1)+len(s2))
	merged = append(merged, s1...)
	if len(s2) > 2 {
		merged = append(merged, s2[1:len(s2)-1]...)
	}
	merged = dedupConsecutivePoints(merged)
	if len(merged) > 3 && pointSegmentDist(merged[0], merged[len(merged)-1], merged[1]) <= eps {
		merged = merged[1:]
	}
	return merged
}

func dedupConsecutivePoints(pts [][2]float64) [][2]float64 {
	if len(pts) == 0 {
		return nil
	}
	out := make([][2]float64, 0, len(pts))
	for _, p := range pts {
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	for len(out) > 1 && out[len(out)-1] == out[0] {
		out = out[:len(out)-1]
	}
	return out
}

func douglasPeucker(pts [][2]float64, eps float64) [][2]float64 {
	if len(pts) <= 2 {
		return append([][2]float64(nil), pts...)
	}
	a, b := pts[0], pts[len(pts)-1]
	maxDist := -1.0
	split := 0
	for i := 1; i < len(pts)-1; i++ {
		d := pointSegmentDist(pts[i], a, b)
		if d > maxDist {
			maxDist = d
			split = i
		}
	}
	if maxDist > eps {
		left := douglasPeucker(pts[:split+1], eps)
		right := douglasPeucker(pts[split:], eps)
		out := make([][2]float64, 0, len(left)+len(right)-1)
		out = append(out, left[:len(left)-1]...)
		out = append(out, right...)
		return out
	}
	return [][2]float64{a, b}
}

func pointSegmentDist(p, a, b [2]float64) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	len2 := dx*dx + dy*dy
	if len2 == 0 {
		return math.Hypot(p[0]-a[0], p[1]-a[1])
	}
	t := ((p[0]-a[0])*dx + (p[1]-a[1])*dy) / len2
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	projX := a[0] + t*dx
	projY := a[1] + t*dy
	return math.Hypot(p[0]-projX, p[1]-projY)
}

func polygonAreaAbs(pts [][2]float64) float64 {
	if len(pts) < 3 {
		return 0
	}
	sum := 0.0
	for i := range pts {
		j := (i + 1) % len(pts)
		sum += pts[i][0]*pts[j][1] - pts[j][0]*pts[i][1]
	}
	return math.Abs(sum) * 0.5
}

// MergeMultiSegment combines multiple disjoint polygon rings into a single
// continuous YOLO-seg contour by bridging each ring at its shortest Euclidean
// vertex pair (matching Ultralytics merge_multi_segment semantics).
func MergeMultiSegment(segments [][][2]float64) [][2]float64 {
	valid := make([][][2]float64, 0, len(segments))
	for _, seg := range segments {
		cleaned := dedupConsecutivePoints(seg)
		if len(cleaned) >= 3 {
			valid = append(valid, cleaned)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	if len(valid) == 1 {
		return valid[0]
	}

	merged := append([][2]float64(nil), valid[0]...)
	remaining := valid[1:]
	for len(remaining) > 0 {
		bestSeg := 0
		bestA, bestB := 0, 0
		bestDist2 := math.Inf(1)

		for si, seg := range remaining {
			for i, pa := range merged {
				for j, pb := range seg {
					dx := pa[0] - pb[0]
					dy := pa[1] - pb[1]
					d2 := dx*dx + dy*dy
					if d2 < bestDist2 {
						bestDist2 = d2
						bestSeg = si
						bestA = i
						bestB = j
					}
				}
			}
		}

		cand := remaining[bestSeg]
		next := make([][2]float64, 0, len(merged)+len(cand)+2)
		next = append(next, merged[:bestA+1]...)
		next = append(next, cand[bestB:]...)
		next = append(next, cand[:bestB+1]...)
		next = append(next, merged[bestA:]...)
		merged = next

		remaining = append(remaining[:bestSeg], remaining[bestSeg+1:]...)
	}
	return merged
}
