package preannotation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type CVATFrame struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}
type CVATLabel struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}
type CVATShape struct {
	Frame   int       `json:"frame"`
	LabelID int       `json:"label_id"`
	Type    string    `json:"type"`
	Points  []float64 `json:"points"`
}
type CVATSnapshot struct {
	Frames  []CVATFrame       `json:"frames"`
	Labels  []CVATLabel       `json:"labels"`
	Shapes  []CVATShape       `json:"shapes"`
	Tags    []json.RawMessage `json:"tags"`
	Tracks  []json.RawMessage `json:"tracks"`
	Version int               `json:"version"`
	Updated string            `json:"updated"`
}
type ExpectedShape struct {
	Frame   int        `json:"frame"`
	LabelID int        `json:"label_id"`
	Points  [4]float64 `json:"points"`
}

type CVATClient struct {
	base  string
	token string
	http  *http.Client
}

func NewCVATClient(base, token string, client *http.Client) (*CVATClient, error) {
	u, e := url.Parse(base)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || token == "" {
		return nil, errors.New("preannotation: invalid configured CVAT connection")
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &CVATClient{strings.TrimRight(base, "/"), token, &copyClient}, nil
}
func (c *CVATClient) request(ctx context.Context, method, path, ct string, body io.Reader, out any) error {
	req, e := http.NewRequestWithContext(ctx, method, c.base+"/api"+path, body)
	if e != nil {
		return errors.New("preannotation: invalid CVAT request")
	}
	req.Header.Set("Authorization", "Token "+c.token)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	res, e := c.http.Do(req)
	if e != nil {
		return errors.New("preannotation: CVAT request outcome unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("preannotation: CVAT returned HTTP %d", res.StatusCode)
	}
	if out == nil {
		_, e = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		return e
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, (32<<20)+1))
	if e != nil || len(data) > 32<<20 || json.Unmarshal(data, out) != nil {
		return errors.New("preannotation: malformed or oversized CVAT response")
	}
	return nil
}
func (c *CVATClient) Snapshot(ctx context.Context, taskID string) (CVATSnapshot, error) {
	var snap CVATSnapshot
	if _, e := strconv.Atoi(taskID); e != nil {
		return snap, errors.New("preannotation: CVAT task id must be numeric")
	}
	path := "/tasks/" + taskID
	var task struct {
		Size    int    `json:"size"`
		Updated string `json:"updated_date"`
	}
	if e := c.request(ctx, "GET", path, "", nil, &task); e != nil {
		return snap, e
	}
	var meta struct {
		Frames []CVATFrame `json:"frames"`
	}
	if e := c.request(ctx, "GET", path+"/data/meta", "", nil, &meta); e != nil {
		return snap, e
	}
	if task.Size != len(meta.Frames) || task.Size == 0 {
		return snap, errors.New("preannotation: CVAT media is incomplete")
	}
	var annotations struct {
		Version int               `json:"version"`
		Shapes  []CVATShape       `json:"shapes"`
		Tags    []json.RawMessage `json:"tags"`
		Tracks  []json.RawMessage `json:"tracks"`
	}
	if e := c.request(ctx, "GET", path+"/annotations", "", nil, &annotations); e != nil {
		return snap, e
	}
	var labels []CVATLabel
	for page := 1; page <= 100; page++ {
		var response struct {
			Results []CVATLabel `json:"results"`
			Next    *string     `json:"next"`
		}
		if e := c.request(ctx, "GET", fmt.Sprintf("/labels?task_id=%s&page_size=100&page=%d", taskID, page), "", nil, &response); e != nil {
			return snap, e
		}
		labels = append(labels, response.Results...)
		if response.Next == nil {
			break
		}
		if page == 100 {
			return snap, errors.New("preannotation: too many label pages")
		}
	}
	return CVATSnapshot{Frames: meta.Frames, Labels: labels, Shapes: annotations.Shapes, Tags: annotations.Tags, Tracks: annotations.Tracks, Version: annotations.Version, Updated: task.Updated}, nil
}
func SnapshotDigest(s CVATSnapshot) string {
	raw, _ := json.Marshal(s)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func ExpectedAnnotations(w Workflow, labels []CVATLabel) ([]ExpectedShape, error) {
	ids := map[string]int{}
	for _, l := range labels {
		if ids[l.Name] != 0 {
			return nil, errors.New("preannotation: duplicate CVAT label")
		}
		ids[l.Name] = l.ID
	}
	result := []ExpectedShape{}
	for _, item := range w.Items {
		for _, box := range item.Annotations {
			if ids[box.Label] == 0 {
				return nil, errors.New("preannotation: CVAT label mapping changed")
			}
			result = append(result, ExpectedShape{Frame: item.Frame, LabelID: ids[box.Label], Points: [4]float64{box.X1, box.Y1, box.X2, box.Y2}})
		}
	}
	return result, nil
}
func VerifyCVAT(s CVATSnapshot, items []Item, expected []ExpectedShape) error {
	if len(s.Frames) != len(items) || len(s.Shapes) != len(expected) || len(s.Tags) > 0 || len(s.Tracks) > 0 {
		return errors.New("preannotation: CVAT counts do not match the complete AI baseline")
	}
	for _, item := range items {
		if item.Frame < 0 || item.Frame >= len(s.Frames) {
			return errors.New("preannotation: invalid frame mapping")
		}
		f := s.Frames[item.Frame]
		if f.Name != item.Filename || f.Width != item.Width || f.Height != item.Height {
			return errors.New("preannotation: CVAT frame mapping differs from source manifest")
		}
	}
	actual := make([]ExpectedShape, 0, len(s.Shapes))
	for _, shape := range s.Shapes {
		if shape.Type != "rectangle" || len(shape.Points) != 4 {
			return errors.New("preannotation: unexpected annotation geometry")
		}
		actual = append(actual, ExpectedShape{Frame: shape.Frame, LabelID: shape.LabelID, Points: [4]float64{shape.Points[0], shape.Points[1], shape.Points[2], shape.Points[3]}})
	}
	less := func(a, b ExpectedShape) int {
		if a.Frame != b.Frame {
			return a.Frame - b.Frame
		}
		if a.LabelID != b.LabelID {
			return a.LabelID - b.LabelID
		}
		for i := range 4 {
			if a.Points[i] < b.Points[i] {
				return -1
			}
			if a.Points[i] > b.Points[i] {
				return 1
			}
		}
		return 0
	}
	slices.SortFunc(actual, less)
	expected = append([]ExpectedShape(nil), expected...)
	slices.SortFunc(expected, less)
	for i, a := range actual {
		b := expected[i]
		if a.Frame != b.Frame || a.LabelID != b.LabelID {
			return errors.New("preannotation: CVAT frame or label mismatch")
		}
		for j := range 4 {
			if !finite(a.Points[j]) || math.Abs(a.Points[j]-b.Points[j]) > 0.05 {
				return errors.New("preannotation: CVAT coordinates differ from the AI baseline")
			}
		}
	}
	return nil
}

func VerifyCVATLabels(actual, baseline []CVATLabel) error {
	if len(actual) != len(baseline) {
		return errors.New("preannotation: CVAT label set changed")
	}
	byID := make(map[int]string, len(baseline))
	for _, label := range baseline {
		if label.ID <= 0 || label.Name == "" {
			return errors.New("preannotation: invalid CVAT baseline labels")
		}
		byID[label.ID] = label.Name
	}
	for _, label := range actual {
		if byID[label.ID] != label.Name {
			return errors.New("preannotation: CVAT label identity changed")
		}
	}
	return nil
}

// SubmitImport performs one write only. The caller persists rqID before calling;
// transport failure is reconciled by ImportStatus, never by replaying this method.
func (c *CVATClient) SubmitImport(ctx context.Context, taskID, rqID string, w Workflow, labels []CVATLabel) error {
	type cocoImage struct {
		ID     int    `json:"id"`
		Name   string `json:"file_name"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	type cocoAnnotation struct {
		ID           int        `json:"id"`
		ImageID      int        `json:"image_id"`
		CategoryID   int        `json:"category_id"`
		Bbox         [4]float64 `json:"bbox"`
		Area         float64    `json:"area"`
		Segmentation []any      `json:"segmentation"`
		IsCrowd      int        `json:"iscrowd"`
	}
	images := []cocoImage{}
	anns := []cocoAnnotation{}
	cats := []map[string]any{}
	for _, l := range labels {
		cats = append(cats, map[string]any{"id": l.ID, "name": l.Name, "supercategory": "defect"})
	}
	expected, e := ExpectedAnnotations(w, labels)
	if e != nil {
		return e
	}
	for _, item := range w.Items {
		images = append(images, cocoImage{item.Frame + 1, item.Filename, item.Width, item.Height})
	}
	for i, shape := range expected {
		p := shape.Points
		b := [4]float64{p[0], p[1], p[2] - p[0], p[3] - p[1]}
		anns = append(anns, cocoAnnotation{i + 1, shape.Frame + 1, shape.LabelID, b, b[2] * b[3], []any{}, 0})
	}
	raw, e := json.Marshal(map[string]any{"images": images, "annotations": anns, "categories": cats})
	if e != nil {
		return e
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, e := writer.CreateFormFile("annotation_file", "preannotations.json")
	if e != nil {
		return e
	}
	if _, e = file.Write(raw); e != nil {
		return e
	}
	if e = writer.Close(); e != nil {
		return e
	}
	var receipt struct {
		ID string `json:"rq_id"`
	}
	e = c.request(ctx, "PUT", "/tasks/"+url.PathEscape(taskID)+"/annotations?format=COCO%201.0&rq_id="+url.QueryEscape(rqID), writer.FormDataContentType(), &body, &receipt)
	if e != nil {
		return e
	}
	if receipt.ID != rqID {
		return errors.New("preannotation: CVAT import identity was not confirmed")
	}
	return nil
}
func (c *CVATClient) ImportStatus(ctx context.Context, rqID string) (string, error) {
	var page struct {
		Results []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"results"`
	}
	if e := c.request(ctx, "GET", "/requests?rq_id="+url.QueryEscape(rqID), "", nil, &page); e != nil {
		return "", e
	}
	for _, entry := range page.Results {
		if entry.ID == rqID {
			return entry.Status, nil
		}
	}
	return "unknown", nil
}
