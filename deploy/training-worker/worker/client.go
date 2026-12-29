package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var errCancellationRequested = errors.New("training cancellation requested")

var workerSensitivePath = regexp.MustCompile(`(?:/home/[^/\s]+|/root|/var/lib/[^/\s]+|/etc/[^/\s]+)(?:/[^\s"'<>]*)?`)

type APIError struct {
	StatusCode int
	Code       string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("training API returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("training API returned HTTP %d: %s", e.StatusCode, e.Code)
}

type Client struct {
	Config Config
	HTTP   *http.Client
}

func NewClient(config Config) *Client {
	return &Client{Config: config, HTTP: &http.Client{Timeout: 10 * time.Minute}}
}

func (c *Client) request(ctx context.Context, method, endpoint string, body []byte, executionToken, claimToken string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.Config.BaseURL+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if executionToken != "" {
		request.Header.Set("X-Training-Execution-Token", executionToken)
	} else {
		request.Header.Set("Authorization", "Bearer "+c.Config.Token)
		request.Header.Set("X-Training-Worker-ID", c.Config.WorkerID)
		request.Header.Set("X-Training-Worker-Generation", strconv.Itoa(c.Config.Generation))
		if claimToken != "" {
			request.Header.Set("X-Training-Claim-Token", claimToken)
		}
	}
	return c.HTTP.Do(request)
}

func (c *Client) decodeResponse(response *http.Response, output any) error {
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var errorBody errorResponse
		_ = json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&errorBody)
		return &APIError{StatusCode: response.StatusCode, Code: errorBody.ErrorCode}
	}
	if output == nil || response.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(io.LimitReader(response.Body, 64<<20)).Decode(output)
}

func (c *Client) postJSON(ctx context.Context, endpoint string, input, output any, executionToken, claimToken string) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	response, err := c.request(ctx, http.MethodPost, endpoint, body, executionToken, claimToken)
	if err != nil {
		return err
	}
	return c.decodeResponse(response, output)
}

func (c *Client) Register(ctx context.Context, hardware Hardware) error {
	registration := Registration{NodeName: c.Config.NodeName, Hostname: hostname(), Labels: c.Config.Labels, Hardware: hardware, WorkerVersion: "m2", MaxParallelJobs: c.Config.MaxParallelJobs}
	return c.postJSON(ctx, "/api/training-workers/v1/register", registration, nil, "", "")
}

func (c *Client) Heartbeat(ctx context.Context, hardware Hardware) error {
	registration := Registration{NodeName: c.Config.NodeName, Hostname: hostname(), Labels: c.Config.Labels, Hardware: hardware, WorkerVersion: "m2", MaxParallelJobs: c.Config.MaxParallelJobs}
	return c.postJSON(ctx, "/api/training-workers/v1/heartbeat", registration, nil, "", "")
}

func hostname() string {
	value, err := os.Hostname()
	if err != nil {
		return "training-worker"
	}
	return value
}

func (c *Client) Claim(ctx context.Context) (*Claim, error) {
	response, err := c.request(ctx, http.MethodPost, "/api/training-workers/v1/claim", nil, "", "")
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusNoContent {
		_ = response.Body.Close()
		return nil, nil
	}
	var claim Claim
	if err := c.decodeResponse(response, &claim); err != nil {
		return nil, err
	}
	return &claim, nil
}

func (c *Client) Lease(ctx context.Context, claim *Claim) error {
	var job Job
	if err := c.postJSON(ctx, "/api/training-workers/v1/jobs/"+claim.jobID()+"/lease", map[string]any{}, &job, "", claim.ClaimToken); err != nil {
		return err
	}
	claim.updateJob(job)
	if job.Status == "cancelling" {
		return errCancellationRequested
	}
	return nil
}

func (c *Client) Progress(ctx context.Context, claim *Claim, progress map[string]any) error {
	var job Job
	err := c.postJSON(ctx, "/api/training-workers/v1/jobs/"+claim.jobID()+"/progress", progress, &job, "", claim.ClaimToken)
	if err == nil {
		claim.updateJob(job)
	}
	return err
}

func (c *Client) Complete(ctx context.Context, claim *Claim, status string, errorCode, errorMessage string) error {
	job := claim.jobSnapshot()
	var updated Job
	err := c.postJSON(ctx, "/api/training-workers/v1/jobs/"+job.ID+"/complete", map[string]any{"status": status, "version": job.Version, "error_code": errorCode, "error_message": errorMessage}, &updated, "", claim.ClaimToken)
	if err == nil {
		claim.updateJob(updated)
	}
	return err
}

func (c *Client) Manifest(ctx context.Context, claim *Claim) (Manifest, error) {
	var manifest Manifest
	response, err := c.request(ctx, http.MethodGet, "/api/training-workers/v1/jobs/"+claim.jobID()+"/inputs/manifest", nil, claim.ExecutionToken, "")
	if err != nil {
		return manifest, err
	}
	err = c.decodeResponse(response, &manifest)
	return manifest, err
}

func (c *Client) DownloadFile(ctx context.Context, claim *Claim, file FileEntry, destination *os.File, offset int64) error {
	endpoint := "/api/training-workers/v1/jobs/" + claim.jobID() + "/inputs/files/" + path.Base(file.FileID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Config.BaseURL+endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-Training-Execution-Token", claim.ExecutionToken)
	if offset > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return c.decodeResponse(response, nil)
	}
	if offset > 0 && response.StatusCode == http.StatusOK {
		if err := destination.Truncate(0); err != nil {
			return err
		}
		offset = 0
	}
	if _, err := destination.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	_, err = io.Copy(destination, response.Body)
	return err
}

type UploadSession struct {
	ID             string  `json:"id"`
	RelativePath   string  `json:"relative_path"`
	PartSize       int64   `json:"part_size"`
	PartCount      int32   `json:"part_count"`
	CompletedParts []int32 `json:"completed_parts"`
}

func (c *Client) BeginUpload(ctx context.Context, claim *Claim, artifact Artifact) (UploadSession, error) {
	var session UploadSession
	err := c.postJSON(ctx, "/api/training-workers/v1/jobs/"+claim.jobID()+"/outputs/sessions", artifact, &session, claim.ExecutionToken, "")
	return session, err
}

func (c *Client) UploadPart(ctx context.Context, claim *Claim, uploadID string, number int, partSize, total int64, data []byte) error {
	digest := sha256.Sum256(data)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Config.BaseURL+"/api/training-workers/v1/jobs/"+claim.jobID()+"/outputs/parts?upload_id="+uploadID+"&part_number="+strconv.Itoa(number), bytes.NewReader(data))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("X-Training-Execution-Token", claim.ExecutionToken)
	request.Header.Set("X-Training-Part-SHA256", hex.EncodeToString(digest[:]))
	start := int64(number-1) * partSize
	if total == 0 {
		request.Header.Set("Content-Range", "bytes */0")
	} else {
		request.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+int64(len(data))-1, total))
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return err
	}
	return c.decodeResponse(response, nil)
}

func (c *Client) CompleteUpload(ctx context.Context, claim *Claim, uploadID string) error {
	return c.postJSON(ctx, "/api/training-workers/v1/jobs/"+claim.jobID()+"/outputs/complete", map[string]string{"upload_id": uploadID}, nil, claim.ExecutionToken, "")
}

type TrainingMetric struct {
	Sequence int64   `json:"sequence"`
	Epoch    int32   `json:"epoch"`
	Step     int32   `json:"step"`
	Split    string  `json:"split"`
	Name     string  `json:"metric_name"`
	Value    float64 `json:"metric_value"`
	Unit     string  `json:"unit"`
}

type TrainingLog struct {
	Sequence int64  `json:"sequence"`
	Level    string `json:"level"`
	Stage    string `json:"stage"`
	Message  string `json:"message"`
}

func (c *Client) Metrics(ctx context.Context, claim *Claim, items []TrainingMetric) error {
	for i := range items {
		items[i].Name = redactWorkerText(items[i].Name)
		items[i].Split = redactWorkerText(items[i].Split)
		items[i].Unit = redactWorkerText(items[i].Unit)
	}
	var job Job
	err := c.postJSON(ctx, "/api/training-workers/v1/jobs/"+claim.jobID()+"/metrics", items, &job, "", claim.ClaimToken)
	if err == nil {
		claim.updateJob(job)
	}
	return err
}

func (c *Client) Logs(ctx context.Context, claim *Claim, items []TrainingLog) error {
	for i := range items {
		items[i].Stage = redactWorkerText(items[i].Stage)
		items[i].Message = redactWorkerText(items[i].Message)
	}
	var job Job
	err := c.postJSON(ctx, "/api/training-workers/v1/jobs/"+claim.jobID()+"/logs", items, &job, "", claim.ClaimToken)
	if err == nil {
		claim.updateJob(job)
	}
	return err
}

func redactWorkerText(value string) string {
	value = strings.ReplaceAll(value, "/var/lib/aimodel/training/view/", "<view>/")
	value = workerSensitivePath.ReplaceAllString(value, "[redacted_path]")
	lower := strings.ToLower(value)
	for _, marker := range []string{"authorization:", "bearer ", "token=", "password=", "secret="} {
		if index := strings.Index(lower, marker); index >= 0 {
			return value[:index] + marker + "[redacted]"
		}
	}
	return value
}
