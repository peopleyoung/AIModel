// Package annotationsubset manages the lifecycle of manually annotated subsets.
package annotationsubset

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

const (
	Unannotated    = "unannotated"
	Annotated      = "annotated"
	AwaitingReview = "awaiting_review"
	Returned       = "returned"
	Draft          = "draft"
	Approved       = "approved"
	Written        = "written"
)

type Dataset struct {
	Name          string             `json:"name"`
	Specification Specification      `json:"specification"`
	Images        map[string]Image   `json:"images"`
	Previews      map[string]Preview `json:"previews"`
	Tasks         map[string]Task    `json:"tasks"`
}

type Specification struct {
	Version      string   `json:"version"`
	Instructions string   `json:"instructions"`
	Labels       []string `json:"labels"`
	AllowEmpty   bool     `json:"allow_empty"`
}

type Image struct {
	FileID   string `json:"file_id"`
	Filename string `json:"filename"`
	State    string `json:"state"`
	Valid    bool   `json:"valid"`
	Revision int    `json:"revision"`
	Occupant string `json:"occupant,omitempty"`
	Formal   []Mark `json:"formal,omitempty"`
}

type Mark struct {
	Label string `json:"label"`
	Note  string `json:"note,omitempty"`
}

type Preview struct {
	ID        string         `json:"id"`
	Requester string         `json:"requester"`
	ImageIDs  []string       `json:"image_ids"`
	Versions  map[string]int `json:"versions"`
	Confirmed bool           `json:"confirmed"`
	TaskID    string         `json:"task_id,omitempty"`
}

type Task struct {
	ID              string            `json:"id"`
	PreviewID       string            `json:"preview_id"`
	Annotator       string            `json:"annotator"`
	Reviewer        string            `json:"reviewer"`
	Specification   Specification     `json:"specification"`
	ImageIDs        []string          `json:"image_ids"`
	Versions        map[string]int    `json:"versions"`
	Marks           map[string][]Mark `json:"marks"`
	State           string            `json:"state"`
	Revision        int               `json:"revision"`
	ReviewRevision  int               `json:"review_revision,omitempty"`
	ReviewNote      string            `json:"review_note,omitempty"`
	Reviews         []Review          `json:"reviews"`
	WriteOperation  string            `json:"write_operation,omitempty"`
	Receipt         *Receipt          `json:"receipt,omitempty"`
	CreateOperation string            `json:"create_operation"`
	OntologyVersion string            `json:"ontology_version"`
}

type Review struct {
	Revision int    `json:"revision"`
	Approved bool   `json:"approved"`
	Note     string `json:"note,omitempty"`
	Reviewer string `json:"reviewer"`
}

type Receipt struct {
	TaskID         string   `json:"task_id"`
	ReviewRevision int      `json:"review_revision"`
	ImageIDs       []string `json:"image_ids"`
	Annotated      int      `json:"annotated"`
}

type Command struct {
	Action      string            `json:"action"`
	VersionID   string            `json:"version_id"`
	ImageIDs    []string          `json:"image_ids,omitempty"`
	PreviewID   string            `json:"preview_id,omitempty"`
	TaskID      string            `json:"task_id,omitempty"`
	Annotator   string            `json:"annotator,omitempty"`
	Reviewer    string            `json:"reviewer,omitempty"`
	Revision    int               `json:"revision,omitempty"`
	OperationID string            `json:"operation_id,omitempty"`
	Marks       map[string][]Mark `json:"marks,omitempty"`
	Approve     *bool             `json:"approve,omitempty"`
	Note        string            `json:"note,omitempty"`
}

var ErrForbidden = errors.New("annotation operation is unavailable to this actor")
var ErrUnavailable = errors.New("annotation record is unavailable")
var ErrConflict = errors.New("annotation state changed")

func (d *Dataset) AnnotatedCount() int {
	count := 0
	for _, image := range d.Images {
		if image.State == Annotated {
			count++
		}
	}
	return count
}

// Apply runs while the caller holds the dataset row lock.
func (d *Dataset) Apply(cmd Command, actor, ontology string) (any, error) {
	switch cmd.Action {
	case "dataset":
		return map[string]any{"name": d.Name, "specification": d.Specification, "images": d.Images, "annotated": d.AnnotatedCount()}, nil
	case "preview":
		return d.preview(cmd.ImageIDs, actor)
	case "get_preview", "confirm":
		preview, ok := d.Previews[cmd.PreviewID]
		if !ok {
			return nil, ErrUnavailable
		}
		if preview.Requester != actor {
			return nil, ErrForbidden
		}
		if cmd.Action == "confirm" {
			preview.Confirmed = true
			d.Previews[preview.ID] = preview
		}
		return preview, nil
	case "create":
		return d.create(cmd, actor, ontology)
	}
	task, ok := d.Tasks[cmd.TaskID]
	if !ok {
		return nil, ErrUnavailable
	}
	switch cmd.Action {
	case "task":
		return task, nil
	case "record":
		if task.Annotator != actor {
			return nil, ErrForbidden
		}
		if (task.State != Draft && task.State != Returned) || task.Revision != cmd.Revision {
			return nil, ErrConflict
		}
		if len(cmd.Marks) == 0 {
			return nil, errors.New("provide at least one image result")
		}
		for id, marks := range cmd.Marks {
			if !slices.Contains(task.ImageIDs, id) || marks == nil || !d.validMarks(marks) {
				return nil, fmt.Errorf("invalid annotation for image %s", id)
			}
		}
		for id, marks := range cmd.Marks {
			task.Marks[id] = marks
		}
		task.Revision++
	case "submit":
		if task.Annotator != actor {
			return nil, ErrForbidden
		}
		if (task.State != Draft && task.State != Returned) || task.Revision != cmd.Revision {
			return nil, ErrConflict
		}
		var missing []string
		for _, id := range task.ImageIDs {
			if task.Marks[id] == nil {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("complete annotations for %s", strings.Join(missing, ", "))
		}
		task.State = AwaitingReview
		task.Revision++
	case "review":
		if task.Reviewer != actor {
			return nil, ErrForbidden
		}
		if task.State != AwaitingReview || task.Revision != cmd.Revision {
			return nil, ErrConflict
		}
		if cmd.Approve == nil || (!*cmd.Approve && strings.TrimSpace(cmd.Note) == "") {
			return nil, errors.New("provide a decision and a reason for a return")
		}
		task.State = Returned
		task.ReviewRevision = 0
		task.ReviewNote = cmd.Note
		task.Reviews = append(task.Reviews, Review{Revision: task.Revision, Approved: *cmd.Approve, Note: cmd.Note, Reviewer: actor})
		if *cmd.Approve {
			task.State, task.ReviewRevision = Approved, task.Revision
		}
		task.Revision++
	case "writeback":
		return d.writeback(task, cmd)
	default:
		return nil, errors.New("unknown annotation operation")
	}
	d.Tasks[task.ID] = task
	return task, nil
}

func (d *Dataset) preview(ids []string, actor string) (any, error) {
	if len(ids) == 0 || len(ids) > 100 {
		return nil, errors.New("select 1–100 images")
	}
	versions := make(map[string]int, len(ids))
	invalid := make(map[string]string)
	for _, id := range ids {
		image, ok := d.Images[id]
		switch {
		case !ok:
			invalid[id] = "unknown"
		case !image.Valid:
			invalid[id] = "invalid"
		case image.Occupant != "":
			invalid[id] = "occupied"
		case image.State != Unannotated:
			invalid[id] = image.State
		case versions[id] != 0:
			invalid[id] = "duplicate"
		default:
			versions[id] = image.Revision
		}
	}
	if len(invalid) > 0 {
		return map[string]any{"invalid": invalid}, nil
	}
	preview := Preview{ID: uuid.NewString(), Requester: actor, ImageIDs: ids, Versions: versions}
	d.Previews[preview.ID] = preview
	return map[string]any{"preview": preview, "specification": d.Specification}, nil
}

func (d *Dataset) create(cmd Command, actor, ontology string) (any, error) {
	if _, err := uuid.Parse(cmd.OperationID); err != nil || cmd.Annotator == "" || cmd.Reviewer == "" || cmd.Annotator == cmd.Reviewer {
		return nil, errors.New("provide an operation ID and distinct annotator and reviewer")
	}
	preview, ok := d.Previews[cmd.PreviewID]
	if !ok {
		return nil, ErrUnavailable
	}
	if preview.Requester != actor {
		return nil, ErrForbidden
	}
	if !preview.Confirmed {
		return nil, errors.New("confirm the preview in the chat before creating the task")
	}
	for _, task := range d.Tasks {
		if task.CreateOperation == cmd.OperationID {
			if task.PreviewID != cmd.PreviewID || task.Annotator != cmd.Annotator || task.Reviewer != cmd.Reviewer || task.OntologyVersion != ontology {
				return nil, ErrConflict
			}
			return task, nil
		}
	}
	if preview.TaskID != "" {
		return nil, ErrConflict
	}
	if err := d.verifyImages(preview.ImageIDs, preview.Versions, ""); err != nil {
		return nil, err
	}
	task := Task{
		ID: uuid.NewString(), PreviewID: preview.ID, Annotator: cmd.Annotator, Reviewer: cmd.Reviewer,
		Specification: d.Specification, ImageIDs: preview.ImageIDs, Versions: preview.Versions, Marks: map[string][]Mark{},
		State: Draft, Revision: 1, CreateOperation: cmd.OperationID, OntologyVersion: ontology, Reviews: []Review{},
	}
	for _, id := range task.ImageIDs {
		image := d.Images[id]
		image.Occupant = task.ID
		d.Images[id] = image
	}
	preview.TaskID = task.ID
	d.Previews[preview.ID] = preview
	d.Tasks[task.ID] = task
	return task, nil
}

func (d *Dataset) verifyImages(ids []string, versions map[string]int, occupant string) error {
	var changed []string
	for _, id := range ids {
		image, ok := d.Images[id]
		if !ok || !image.Valid || image.State != Unannotated || image.Revision != versions[id] || image.Occupant != occupant {
			changed = append(changed, id)
		}
	}
	if len(changed) > 0 {
		return fmt.Errorf("%w for %s", ErrConflict, strings.Join(changed, ", "))
	}
	return nil
}

func (d *Dataset) writeback(task Task, cmd Command) (any, error) {
	if _, err := uuid.Parse(cmd.OperationID); err != nil {
		return nil, errors.New("provide an operation ID")
	}
	for _, item := range d.Tasks {
		if item.WriteOperation == cmd.OperationID && (item.ID != task.ID || item.ReviewRevision != cmd.Revision) {
			return nil, ErrConflict
		}
	}
	if task.Receipt != nil && cmd.Revision == task.ReviewRevision {
		return task.Receipt, nil
	}
	if task.State != Approved || cmd.Revision != task.ReviewRevision {
		return nil, ErrConflict
	}
	if err := d.verifyImages(task.ImageIDs, task.Versions, task.ID); err != nil {
		return nil, err
	}
	for _, id := range task.ImageIDs {
		image := d.Images[id]
		image.Formal = task.Marks[id]
		image.State = Annotated
		image.Occupant = ""
		image.Revision++
		d.Images[id] = image
	}
	task.Receipt = &Receipt{TaskID: task.ID, ReviewRevision: task.ReviewRevision, ImageIDs: task.ImageIDs, Annotated: d.AnnotatedCount()}
	task.State, task.WriteOperation = Written, cmd.OperationID
	task.Revision++
	d.Tasks[task.ID] = task
	return task.Receipt, nil
}

func (d *Dataset) validMarks(marks []Mark) bool {
	if len(marks) == 0 {
		return d.Specification.AllowEmpty
	}
	if len(marks) > 100 {
		return false
	}
	for _, mark := range marks {
		if !slices.Contains(d.Specification.Labels, mark.Label) || len(mark.Note) > 1000 {
			return false
		}
	}
	return true
}

func Decode(raw []byte) (Dataset, error) {
	var dataset Dataset
	if err := json.Unmarshal(raw, &dataset); err != nil {
		return dataset, err
	}
	if dataset.Images == nil || dataset.Previews == nil || dataset.Tasks == nil {
		return dataset, errors.New("invalid dataset record")
	}
	return dataset, nil
}
