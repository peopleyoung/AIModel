package preannotation

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
)

type WorkflowStatus string

const (
	StatusInventory           WorkflowStatus = "inventory"
	StatusAnnotating          WorkflowStatus = "annotating"
	StatusValidating          WorkflowStatus = "validating"
	StatusImporting           WorkflowStatus = "importing"
	StatusVerifying           WorkflowStatus = "verifying"
	StatusReadyForHumanReview WorkflowStatus = "ready_for_human_review"
	StatusPaused              WorkflowStatus = "paused"
	StatusFailed              WorkflowStatus = "failed"
	StatusCancelled           WorkflowStatus = "cancelled"
)

type ItemStatus string

const (
	ItemUnread      ItemStatus = "unread"
	ItemProcessing  ItemStatus = "processing"
	ItemDetected    ItemStatus = "detected"
	ItemNoDetection ItemStatus = "no_detection"
	ItemNeedsReview ItemStatus = "needs_review"
	ItemFailed      ItemStatus = "failed"
)

type Region struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Box struct {
	Label string  `json:"label"`
	X1    float64 `json:"x1"`
	Y1    float64 `json:"y1"`
	X2    float64 `json:"x2"`
	Y2    float64 `json:"y2"`
}

type Result struct {
	Status ItemStatus `json:"status"`
	Boxes  []Box      `json:"boxes"`
}

type Assignment struct {
	Region Region   `json:"region"`
	Labels []string `json:"labels"`
}

type Observation struct {
	Region Region `json:"region"`
	Result Result `json:"result"`
}

func Aggregate(item Item, labels []string, observations []Observation) (Item, error) {
	if len(observations) == 0 {
		return item, errors.New("preannotation: image has no crop observations")
	}
	allowed := make(map[string]bool, len(labels))
	for _, label := range labels {
		allowed[label] = true
	}
	item.Coverage = make([]Region, 0, len(observations))
	item.Annotations = nil
	needsReview := false
	for _, observation := range observations {
		boxes, err := (Assignment{Region: observation.Region, Labels: labels}).ValidateResult(observation.Result)
		if err != nil {
			return item, err
		}
		item.Coverage = append(item.Coverage, observation.Region)
		needsReview = needsReview || observation.Result.Status == ItemNeedsReview
		for _, box := range boxes {
			duplicate := false
			for _, prior := range item.Annotations {
				if box.Label == prior.Label && intersectionOverUnion(box, prior) >= 0.7 {
					duplicate = true
					break
				}
			}
			if !duplicate {
				item.Annotations = append(item.Annotations, box)
			}
		}
	}
	for _, box := range item.Annotations {
		if !allowed[box.Label] {
			return item, errors.New("preannotation: aggregated annotation label is invalid")
		}
	}
	if !coversImage(item.Width, item.Height, item.Coverage) {
		return item, errors.New("preannotation: image crop observations do not cover the full image")
	}
	switch {
	case needsReview:
		item.Status = ItemNeedsReview
	case len(item.Annotations) > 0:
		item.Status = ItemDetected
	default:
		item.Status = ItemNoDetection
	}
	return item, nil
}

func intersectionOverUnion(a, b Box) float64 {
	x1, y1, x2, y2 := math.Max(a.X1, b.X1), math.Max(a.Y1, b.Y1), math.Min(a.X2, b.X2), math.Min(a.Y2, b.Y2)
	intersection := math.Max(0, x2-x1) * math.Max(0, y2-y1)
	union := (a.X2-a.X1)*(a.Y2-a.Y1) + (b.X2-b.X1)*(b.Y2-b.Y1) - intersection
	if union <= 0 {
		return 0
	}
	return intersection / union
}

func PlanRegions(width, height, tileSize, overlap int) ([]Region, error) {
	if width <= 0 || height <= 0 || width > 65535 || height > 65535 || tileSize <= 0 || tileSize > 2048 || overlap < 0 || overlap >= tileSize {
		return nil, errors.New("preannotation: invalid image tiling dimensions")
	}
	axis := func(size int) []int {
		if size <= tileSize {
			return []int{0}
		}
		stride := tileSize - overlap
		positions := make([]int, 0, (size+stride-1)/stride)
		for start := 0; start+tileSize < size; start += stride {
			positions = append(positions, start)
		}
		last := size - tileSize
		if len(positions) == 0 || positions[len(positions)-1] != last {
			positions = append(positions, last)
		}
		return positions
	}
	var regions []Region
	for _, y := range axis(height) {
		for _, x := range axis(width) {
			regions = append(regions, Region{X: x, Y: y, Width: min(tileSize, width), Height: min(tileSize, height)})
		}
	}
	return regions, nil
}

func (a Assignment) ValidateResult(result Result) ([]Box, error) {
	if a.Region.X < 0 || a.Region.Y < 0 || a.Region.Width <= 0 || a.Region.Height <= 0 {
		return nil, errors.New("preannotation: invalid crop assignment")
	}
	if result.Status != ItemDetected && result.Status != ItemNoDetection && result.Status != ItemNeedsReview {
		return nil, errors.New("preannotation: crop result must be a reviewed visual state")
	}
	allowed := make(map[string]bool, len(a.Labels))
	for _, label := range a.Labels {
		allowed[label] = true
	}
	boxes := make([]Box, 0, len(result.Boxes))
	for _, box := range result.Boxes {
		if !allowed[box.Label] || !finite(box.X1) || !finite(box.Y1) || !finite(box.X2) || !finite(box.Y2) || box.X1 < 0 || box.Y1 < 0 || box.X2 > float64(a.Region.Width) || box.Y2 > float64(a.Region.Height) || box.X2 <= box.X1 || box.Y2 <= box.Y1 {
			return nil, errors.New("preannotation: crop annotation is invalid")
		}
		box.X1 += float64(a.Region.X)
		box.X2 += float64(a.Region.X)
		box.Y1 += float64(a.Region.Y)
		box.Y2 += float64(a.Region.Y)
		boxes = append(boxes, box)
	}
	if result.Status == ItemDetected && len(boxes) == 0 || result.Status == ItemNoDetection && len(boxes) != 0 {
		return nil, errors.New("preannotation: crop result status does not match its annotations")
	}
	return boxes, nil
}

type Item struct {
	AttachmentID string     `json:"attachment_id"`
	Filename     string     `json:"filename"`
	SHA256       string     `json:"sha256"`
	Frame        int        `json:"frame"`
	Width        int        `json:"width"`
	Height       int        `json:"height"`
	Status       ItemStatus `json:"status"`
	Coverage     []Region   `json:"coverage"`
	Annotations  []Box      `json:"annotations"`
}

type Workflow struct {
	ID                string          `json:"id"`
	Status            WorkflowStatus  `json:"status"`
	ExpectedItems     int             `json:"expected_items"`
	SourceManifestSHA string          `json:"source_manifest_sha256"`
	AllowedLabels     map[string]bool `json:"-"`
	Items             []Item          `json:"items"`
}

type Counts struct {
	Detected    int `json:"detected"`
	NoDetection int `json:"no_detection"`
	NeedsReview int `json:"needs_review"`
	Unread      int `json:"unread"`
	Processing  int `json:"processing"`
	Failed      int `json:"failed"`
}

func (w Workflow) Counts() Counts {
	var counts Counts
	for _, item := range w.Items {
		switch item.Status {
		case ItemDetected:
			counts.Detected++
		case ItemNoDetection:
			counts.NoDetection++
		case ItemNeedsReview:
			counts.NeedsReview++
		case ItemProcessing:
			counts.Processing++
		case ItemFailed:
			counts.Failed++
		default:
			counts.Unread++
		}
	}
	return counts
}

func (w Workflow) ValidateForImport() error {
	if w.Status != StatusValidating {
		return errors.New("preannotation: workflow is not validating")
	}
	if w.ExpectedItems <= 0 || len(w.Items) != w.ExpectedItems {
		return fmt.Errorf("preannotation: manifest has %d of %d expected items", len(w.Items), w.ExpectedItems)
	}
	seenAttachments := make(map[string]bool, len(w.Items))
	seenFrames := make(map[int]bool, len(w.Items))
	frames := make([]int, 0, len(w.Items))
	for _, item := range w.Items {
		if item.AttachmentID == "" || seenAttachments[item.AttachmentID] {
			return errors.New("preannotation: attachment manifest contains a missing or duplicate identity")
		}
		seenAttachments[item.AttachmentID] = true
		if item.Frame < 0 || seenFrames[item.Frame] {
			return errors.New("preannotation: frame mapping is negative or duplicated")
		}
		seenFrames[item.Frame] = true
		frames = append(frames, item.Frame)
		if item.Filename == "" || !validSHA256(item.SHA256) || item.Width <= 0 || item.Height <= 0 || item.Width > 65535 || item.Height > 65535 {
			return fmt.Errorf("preannotation: item %s has invalid source metadata", item.AttachmentID)
		}
		if item.Status != ItemDetected && item.Status != ItemNoDetection && item.Status != ItemNeedsReview {
			return fmt.Errorf("preannotation: item %s is not completely processed", item.AttachmentID)
		}
		if len(item.Coverage) == 0 {
			return fmt.Errorf("preannotation: item %s has no recorded visual coverage", item.AttachmentID)
		}
		for _, region := range item.Coverage {
			if region.X < 0 || region.Y < 0 || region.Width <= 0 || region.Height <= 0 || region.X+region.Width > item.Width || region.Y+region.Height > item.Height {
				return fmt.Errorf("preannotation: item %s has invalid visual coverage", item.AttachmentID)
			}
		}
		if !coversImage(item.Width, item.Height, item.Coverage) {
			return fmt.Errorf("preannotation: item %s has incomplete visual coverage", item.AttachmentID)
		}
		for _, box := range item.Annotations {
			if !w.AllowedLabels[box.Label] || !finite(box.X1) || !finite(box.Y1) || !finite(box.X2) || !finite(box.Y2) || box.X1 < 0 || box.Y1 < 0 || box.X2 > float64(item.Width) || box.Y2 > float64(item.Height) || box.X2 <= box.X1 || box.Y2 <= box.Y1 {
				return fmt.Errorf("preannotation: item %s has an invalid annotation", item.AttachmentID)
			}
		}
		if item.Status == ItemNoDetection && len(item.Annotations) != 0 {
			return fmt.Errorf("preannotation: item %s is no-detection but contains annotations", item.AttachmentID)
		}
		if item.Status == ItemDetected && len(item.Annotations) == 0 {
			return fmt.Errorf("preannotation: item %s is detected but has no annotations", item.AttachmentID)
		}
	}
	for frame := range len(frames) {
		if !seenFrames[frame] {
			return errors.New("preannotation: frame mapping is not contiguous from zero")
		}
	}
	return nil
}

// coversImage checks the rectangle union by horizontal bands, so cost depends
// on the number of crop regions rather than the number of source pixels.
func coversImage(width, height int, regions []Region) bool {
	boundaries := []int{0, height}
	for _, region := range regions {
		boundaries = append(boundaries, region.Y, region.Y+region.Height)
	}
	slices.Sort(boundaries)
	for i := 0; i+1 < len(boundaries); i++ {
		top, bottom := boundaries[i], boundaries[i+1]
		if top == bottom {
			continue
		}
		intervals := make([][2]int, 0, len(regions))
		for _, region := range regions {
			if region.Y <= top && region.Y+region.Height >= bottom {
				intervals = append(intervals, [2]int{region.X, region.X + region.Width})
			}
		}
		slices.SortFunc(intervals, func(a, b [2]int) int {
			if a[0] < b[0] {
				return -1
			}
			if a[0] > b[0] {
				return 1
			}
			return a[1] - b[1]
		})
		coveredUntil := 0
		for _, interval := range intervals {
			if interval[0] > coveredUntil {
				return false
			}
			if interval[1] > coveredUntil {
				coveredUntil = interval[1]
			}
		}
		if coveredUntil < width {
			return false
		}
	}
	return len(regions) > 0
}

func ImportIdempotencyKey(workflowID, manifestSHA256 string) (string, error) {
	if workflowID == "" || !validSHA256(manifestSHA256) {
		return "", errors.New("preannotation: invalid import identity")
	}
	sum := sha256.Sum256([]byte(workflowID + "\x00" + manifestSHA256))
	return "preannotation:" + hex.EncodeToString(sum[:]), nil
}

func CanTransition(from, to WorkflowStatus) bool {
	allowed := map[WorkflowStatus]map[WorkflowStatus]bool{
		StatusInventory:  {StatusAnnotating: true, StatusPaused: true, StatusFailed: true, StatusCancelled: true},
		StatusAnnotating: {StatusValidating: true, StatusPaused: true, StatusFailed: true, StatusCancelled: true},
		StatusValidating: {StatusAnnotating: true, StatusImporting: true, StatusPaused: true, StatusFailed: true, StatusCancelled: true},
		StatusImporting:  {StatusVerifying: true, StatusPaused: true, StatusFailed: true, StatusCancelled: true},
		StatusVerifying:  {StatusReadyForHumanReview: true, StatusPaused: true, StatusFailed: true, StatusCancelled: true},
		StatusPaused:     {StatusAnnotating: true, StatusValidating: true, StatusImporting: true, StatusVerifying: true, StatusCancelled: true},
	}
	return allowed[from][to]
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			if char < 'a' || char > 'f' {
				return false
			}
		}
	}
	return true
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// Batch is an immutable assignment, not a general-purpose issue run. Each run
// sees one native-resolution crop and can only submit its structured result.
type Batch struct {
	WorkflowID   string     `json:"workflow_id"`
	UnitID       string     `json:"unit_id"`
	Assignment   Assignment `json:"assignment"`
	Instructions string     `json:"instructions"`
}
