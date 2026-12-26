package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type trainingWorkerContextKey struct{}
type trainingWorkerIdentity struct{ Worker db.TrainingWorker }
type trainingExecutionContextKey struct{}
type trainingExecutionIdentity struct {
	WorkspaceID pgtype.UUID
	JobID       pgtype.UUID
	WorkerID    pgtype.UUID
	ClaimToken  pgtype.UUID
}

type trainingWorkerView struct {
	ID              pgtype.UUID        `json:"id"`
	WorkspaceID     pgtype.UUID        `json:"workspace_id"`
	NodeName        string             `json:"node_name"`
	Hostname        string             `json:"hostname"`
	State           string             `json:"state"`
	TokenGeneration int32              `json:"token_generation"`
	ProtocolVersion int32              `json:"protocol_version"`
	WorkerVersion   string             `json:"worker_version"`
	Labels          json.RawMessage    `json:"labels"`
	Hardware        json.RawMessage    `json:"hardware"`
	GpuCount        int32              `json:"gpu_count"`
	MaxParallelJobs int32              `json:"max_parallel_jobs"`
	LastHeartbeatAt pgtype.Timestamptz `json:"last_heartbeat_at"`
	LastClaimAt     pgtype.Timestamptz `json:"last_claim_at"`
	RegisteredAt    pgtype.Timestamptz `json:"registered_at"`
	UpdatedAt       pgtype.Timestamptz `json:"updated_at"`
	RevokedAt       pgtype.Timestamptz `json:"revoked_at"`
	ActiveJobs      int                `json:"active_jobs"`
}

func publicTrainingWorker(worker db.TrainingWorker, administrator ...bool) trainingWorkerView {
	var hardware service.TrainingHardware
	if json.Unmarshal(worker.Hardware, &hardware) == nil {
		if len(administrator) == 0 || !administrator[0] {
			links := 0
			for left := range hardware.P2PMatrix {
				for right := left + 1; right < len(hardware.P2PMatrix[left]); right++ {
					if hardware.P2PMatrix[left][right] {
						links++
					}
				}
			}
			gpuLabel := "GPU"
			if len(hardware.GPUs) != 1 {
				gpuLabel = "GPUs"
			}
			peerLabel := "peer link"
			if links != 1 {
				peerLabel = "peer links"
			}
			hardware.P2PSummary = fmt.Sprintf("%d %s, %d %s", len(hardware.GPUs), gpuLabel, links, peerLabel)
			for i := range hardware.GPUs {
				hardware.GPUs[i].UUID = ""
				hardware.GPUs[i].PCIBusID = ""
			}
			hardware.OrderedIndices = nil
			hardware.P2PMatrix = nil
			hardware.HostMemoryBytes = 0
			hardware.DiskFreeBytes = 0
		} else {
			hardware.P2PSummary = ""
		}
		for i := range hardware.GPUs {
			hardware.GPUs[i].Model = service.RedactTrainingText(hardware.GPUs[i].Model)
		}
		for i := range hardware.PretrainedCache {
			hardware.PretrainedCache[i] = service.RedactTrainingText(hardware.PretrainedCache[i])
		}
		worker.Hardware, _ = json.Marshal(hardware)
	}
	var labels map[string]string
	if json.Unmarshal(worker.Labels, &labels) == nil {
		for key, value := range labels {
			labels[key] = strings.TrimPrefix(service.RedactTrainingText(key+"="+value), key+"=")
		}
		worker.Labels, _ = json.Marshal(labels)
	}
	worker.NodeName = service.RedactTrainingText(worker.NodeName)
	worker.Hostname = ""
	return trainingWorkerView{ID: worker.ID, WorkspaceID: worker.WorkspaceID, NodeName: worker.NodeName, Hostname: worker.Hostname, State: worker.State, TokenGeneration: worker.TokenGeneration, ProtocolVersion: worker.ProtocolVersion, WorkerVersion: worker.WorkerVersion, Labels: json.RawMessage(worker.Labels), Hardware: json.RawMessage(worker.Hardware), GpuCount: worker.GpuCount, MaxParallelJobs: worker.MaxParallelJobs, LastHeartbeatAt: worker.LastHeartbeatAt, LastClaimAt: worker.LastClaimAt, RegisteredAt: worker.RegisteredAt, UpdatedAt: worker.UpdatedAt, RevokedAt: worker.RevokedAt}
}

type trainingWorkerCredentialView struct {
	Worker trainingWorkerView `json:"worker"`
	Token  string             `json:"token"`
}

type trainingWorkerClaimJobView struct {
	ID                      pgtype.UUID        `json:"id"`
	WorkspaceID             pgtype.UUID        `json:"workspace_id"`
	ProjectID               pgtype.UUID        `json:"project_id"`
	Version                 int64              `json:"version"`
	AttemptCount            int32              `json:"attempt_count"`
	MaxAttempts             int32              `json:"max_attempts"`
	Status                  string             `json:"status"`
	LeaseUntil              pgtype.Timestamptz `json:"lease_until"`
	ExecutionTokenExpiresAt pgtype.Timestamptz `json:"execution_token_expires_at"`
	Title                   string             `json:"title"`
	Recipe                  json.RawMessage    `json:"recipe"`
	RecipeDigest            string             `json:"recipe_digest"`
	DatasetAssetID          pgtype.UUID        `json:"dataset_asset_id"`
	DatasetVersionID        pgtype.UUID        `json:"dataset_version_id"`
	DatasetManifestDigest   string             `json:"dataset_manifest_digest"`
	WorkerID                pgtype.UUID        `json:"worker_id"`
	AllocatedGPUIndices     []int32            `json:"allocated_gpu_indices"`
	AllocatedGPUUUIDs       []string           `json:"allocated_gpu_uuids"`
	ProgressCurrent         int32              `json:"progress_current"`
	ProgressTotal           int32              `json:"progress_total"`
	ProgressStage           string             `json:"progress_stage"`
	CurrentEpoch            int32              `json:"current_epoch"`
	TotalEpochs             int32              `json:"total_epochs"`
	Result                  json.RawMessage    `json:"result"`
}

type trainingWorkerClaimView struct {
	Job            trainingWorkerClaimJobView `json:"job"`
	ClaimToken     string                     `json:"claim_token"`
	ExecutionToken string                     `json:"execution_token"`
}

func publicTrainingClaim(result service.TrainingClaimResult) trainingWorkerClaimView {
	j := result.Job
	return trainingWorkerClaimView{Job: trainingWorkerClaimJobView{ID: j.ID, WorkspaceID: j.WorkspaceID, ProjectID: j.ProjectID, Version: j.Version, AttemptCount: j.AttemptCount, MaxAttempts: j.MaxAttempts, Status: j.Status, LeaseUntil: j.LeaseUntil, ExecutionTokenExpiresAt: j.ExecutionTokenExpiresAt, Title: j.Title, Recipe: json.RawMessage(j.Recipe), RecipeDigest: j.RecipeDigest, DatasetAssetID: j.DatasetAssetID, DatasetVersionID: j.DatasetVersionID, DatasetManifestDigest: j.DatasetManifestDigest, WorkerID: j.WorkerID, AllocatedGPUIndices: j.AllocatedGpuIndices, AllocatedGPUUUIDs: j.AllocatedGpuUuids, ProgressCurrent: j.ProgressCurrent, ProgressTotal: j.ProgressTotal, ProgressStage: j.ProgressStage, CurrentEpoch: j.CurrentEpoch, TotalEpochs: j.TotalEpochs, Result: json.RawMessage(j.Result)}, ClaimToken: result.ClaimToken, ExecutionToken: result.ExecutionToken}
}

func (h *Handler) TrainingWorkerAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Training == nil {
			writeError(w, 503, "training service unavailable")
			return
		}
		parsedID, err := uuid.Parse(strings.TrimSpace(r.Header.Get("X-Training-Worker-ID")))
		if err != nil {
			writeErrorCode(w, http.StatusUnauthorized, "training_unauthorized", "worker credentials are invalid")
			return
		}
		id := pgtype.UUID{Bytes: [16]byte(parsedID), Valid: true}
		generation, e := strconv.Atoi(r.Header.Get("X-Training-Worker-Generation"))
		if e != nil || generation < 1 || generation > math.MaxInt32 {
			writeErrorCode(w, 401, "training_unauthorized", "worker credentials are invalid")
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(auth) < 8 || !strings.EqualFold(auth[:7], "Bearer ") {
			writeErrorCode(w, 401, "training_unauthorized", "worker credentials are invalid")
			return
		}
		worker, e := h.Training.AuthenticateWorker(r.Context(), id, int32(generation), strings.TrimSpace(auth[7:]))
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), trainingWorkerContextKey{}, trainingWorkerIdentity{Worker: worker})))
	})
}
func trainingWorkerFrom(r *http.Request) (db.TrainingWorker, bool) {
	v, ok := r.Context().Value(trainingWorkerContextKey{}).(trainingWorkerIdentity)
	return v.Worker, ok
}

func (h *Handler) TrainingExecutionAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Training == nil {
			writeError(w, http.StatusServiceUnavailable, "training service unavailable")
			return
		}
		jobID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
		if !ok {
			return
		}
		token := strings.TrimSpace(r.Header.Get("X-Training-Execution-Token"))
		job, err := h.Training.AuthenticateTrainingExecution(r.Context(), jobID, token)
		if err != nil {
			trainingHTTPError(w, err, r)
			return
		}
		worker, err := h.Training.Queries.GetTrainingWorker(r.Context(), db.GetTrainingWorkerParams{WorkspaceID: job.WorkspaceID, ID: job.WorkerID})
		if err != nil || worker.State == "revoked" {
			writeErrorCode(w, http.StatusUnauthorized, "training_unauthorized", "worker credentials are invalid")
			return
		}
		ctx := context.WithValue(r.Context(), trainingWorkerContextKey{}, trainingWorkerIdentity{Worker: worker})
		ctx = context.WithValue(ctx, trainingExecutionContextKey{}, trainingExecutionIdentity{WorkspaceID: job.WorkspaceID, JobID: job.ID, WorkerID: job.WorkerID, ClaimToken: job.ClaimToken})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func parseWorkerClaim(w http.ResponseWriter, r *http.Request, jobID pgtype.UUID) (service.TrainingClaim, bool) {
	if identity, ok := r.Context().Value(trainingExecutionContextKey{}).(trainingExecutionIdentity); ok {
		if identity.JobID != jobID {
			writeErrorCode(w, http.StatusUnauthorized, "training_unauthorized", "execution credentials are invalid")
			return service.TrainingClaim{}, false
		}
		return service.TrainingClaim{WorkerID: identity.WorkerID, JobID: identity.JobID, ClaimToken: identity.ClaimToken}, true
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		writeError(w, 401, "worker authentication required")
		return service.TrainingClaim{}, false
	}
	raw := r.Header.Get("X-Training-Claim-Token")
	id, e := uuid.Parse(raw)
	if e != nil {
		writeErrorCode(w, 409, "lease_lost", "worker lease is no longer valid")
		return service.TrainingClaim{}, false
	}
	return service.TrainingClaim{WorkerID: worker.ID, JobID: jobID, ClaimToken: pgtype.UUID{Bytes: [16]byte(id), Valid: true}}, true
}

func (h *Handler) TrainingWorkerHeartbeat(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var in service.TrainingWorkerRegistration
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid heartbeat")
		return
	}
	out, e := s.Heartbeat(r.Context(), worker.WorkspaceID, worker.ID, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, publicTrainingWorker(out))
}

func (h *Handler) TrainingWorkerClaim(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	out, e := s.ClaimJob(r.Context(), worker.WorkspaceID, worker.ID)
	if e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, publicTrainingClaim(out))
}

func (h *Handler) TrainingWorkerLease(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	out, e := s.RenewLease(r.Context(), claimWorkspace(r, claim), claim)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, safeWorkerJob(out))
}

func (h *Handler) TrainingWorkerStatus(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var in service.TrainingProgress
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid progress")
		return
	}
	out, e := s.AppendProgress(r.Context(), claimWorkspace(r, claim), claim, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, safeWorkerJob(out))
}

func (h *Handler) TrainingWorkerMetrics(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var in []service.TrainingMetricInput
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid metrics")
		return
	}
	out, e := s.AppendMetrics(r.Context(), claimWorkspace(r, claim), claim, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, safeWorkerJob(out))
}

func (h *Handler) TrainingWorkerLogs(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var in []service.TrainingLogInput
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid logs")
		return
	}
	out, e := s.AppendLogs(r.Context(), claimWorkspace(r, claim), claim, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, safeWorkerJob(out))
}

func (h *Handler) TrainingWorkerDatasetManifest(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	token := strings.TrimSpace(r.Header.Get("X-Training-Execution-Token"))
	out, e := s.DatasetManifest(r.Context(), worker.WorkspaceID, job, token)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	for i := range out.Files {
		out.Files[i].StoreID = ""
		out.Files[i].ObjectKey = ""
	}
	writeJSON(w, 200, out)
}

func (h *Handler) TrainingWorkerDatasetFile(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	file, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "fileId"), "file_id")
	if !ok {
		return
	}
	token := strings.TrimSpace(r.Header.Get("X-Training-Execution-Token"))
	body, size, e := s.OpenDatasetFile(r.Context(), worker.WorkspaceID, job, file, token, nil)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	defer func() { _ = body.Close() }()
	var span *assetstore.ByteRange
	status := http.StatusOK
	start, end := int64(0), size-1
	if raw := r.Header.Get("Range"); raw != "" {
		parsed, valid := service.ParseTrainingByteRange(raw, size)
		if !valid {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			writeError(w, http.StatusRequestedRangeNotSatisfiable, "invalid range")
			return
		}
		span = &parsed
		_ = body.Close()
		body, _, e = s.OpenDatasetFile(r.Context(), worker.WorkspaceID, job, file, token, span)
		if e != nil {
			trainingHTTPError(w, e, r)
			return
		}
		start = parsed.Offset
		end = parsed.Offset + parsed.Length - 1
		status = http.StatusPartialContent
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	if status == http.StatusPartialContent {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}
	w.WriteHeader(status)
	_, _ = io.Copy(w, body)
}

func (h *Handler) TrainingWorkerOutputSession(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var in service.TrainingArtifactSpec
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid artifact session")
		return
	}
	out, e := s.BeginArtifactUpload(r.Context(), worker.WorkspaceID, claim, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 201, out)
}

func (h *Handler) TrainingWorkerOutputPart(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	upload, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("upload_id"), "upload_id")
	if !ok {
		return
	}
	rawNumber := chi.URLParam(r, "partNumber")
	if rawNumber == "" {
		rawNumber = r.URL.Query().Get("part_number")
	}
	number, e := strconv.Atoi(rawNumber)
	if e != nil || number < 1 {
		writeError(w, 400, "invalid part number")
		return
	}
	if r.ContentLength < 0 || r.ContentLength > 64<<20 {
		writeError(w, 413, "invalid artifact part size")
		return
	}
	digest := r.Header.Get("X-Training-Part-SHA256")
	part, e := s.WriteArtifactPart(r.Context(), worker.WorkspaceID, claim, upload, int32(number), r.ContentLength, digest, r.Header.Get("Content-Range"), io.LimitReader(r.Body, (64<<20)+1))
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, part)
}

func (h *Handler) TrainingWorkerOutputComplete(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	var in struct {
		UploadID string `json:"upload_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		writeError(w, 400, "invalid artifact completion")
		return
	}
	id, ok := parseUUIDOrBadRequest(w, in.UploadID, "upload_id")
	if !ok {
		return
	}
	if _, e := s.CompleteArtifacts(r.Context(), worker.WorkspaceID, claim, id); e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, map[string]any{"complete": true})
}

func (h *Handler) TrainingWorkerComplete(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	worker, ok := trainingWorkerFrom(r)
	if !ok {
		return
	}
	job, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "jobId"), "job_id")
	if !ok {
		return
	}
	claim, ok := parseWorkerClaim(w, r, job)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	var in service.TrainingCompletion
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeError(w, 400, "invalid training completion")
		return
	}
	out, e := s.CompleteJob(r.Context(), worker.WorkspaceID, claim, in)
	if e != nil {
		trainingHTTPError(w, e, r)
		return
	}
	writeJSON(w, 200, safeWorkerJob(out))
}

func claimWorkspace(r *http.Request, c service.TrainingClaim) pgtype.UUID {
	if worker, ok := trainingWorkerFrom(r); ok {
		return worker.WorkspaceID
	}
	return pgtype.UUID{}
}
func safeWorkerJob(j db.TrainingJob) trainingWorkerClaimJobView {
	return trainingWorkerClaimJobView{ID: j.ID, WorkspaceID: j.WorkspaceID, ProjectID: j.ProjectID, Version: j.Version, AttemptCount: j.AttemptCount, MaxAttempts: j.MaxAttempts, Status: j.Status, LeaseUntil: j.LeaseUntil, ExecutionTokenExpiresAt: j.ExecutionTokenExpiresAt, Title: j.Title, Recipe: json.RawMessage(j.Recipe), RecipeDigest: j.RecipeDigest, DatasetAssetID: j.DatasetAssetID, DatasetVersionID: j.DatasetVersionID, DatasetManifestDigest: j.DatasetManifestDigest, WorkerID: j.WorkerID, AllocatedGPUIndices: j.AllocatedGpuIndices, AllocatedGPUUUIDs: j.AllocatedGpuUuids, ProgressCurrent: j.ProgressCurrent, ProgressTotal: j.ProgressTotal, ProgressStage: j.ProgressStage, CurrentEpoch: j.CurrentEpoch, TotalEpochs: j.TotalEpochs, Result: json.RawMessage(j.Result)}
}
