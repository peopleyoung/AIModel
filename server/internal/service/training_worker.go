package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

type TrainingGPU struct {
	Index           int32  `json:"index"`
	UUID            string `json:"uuid"`
	Model           string `json:"model,omitempty"`
	PCIBusID        string `json:"pci_bus_id,omitempty"`
	MemoryBytes     int64  `json:"memory_bytes"`
	FreeMemoryBytes int64  `json:"free_memory_bytes"`
}
type TrainingHardware struct {
	ComputeType      string        `json:"compute_type,omitempty"`
	CPUCount         int32         `json:"cpu_count,omitempty"`
	OrderedIndices   []int32       `json:"ordered_indices,omitempty"`
	AvailableIndices []int32       `json:"available_indices,omitempty"`
	GPUs             []TrainingGPU `json:"gpus,omitempty"`
	P2PMatrix        [][]bool      `json:"p2p_matrix,omitempty"`
	HostMemoryBytes  int64         `json:"host_memory_bytes,omitempty"`
	DiskFreeBytes    int64         `json:"disk_free_bytes,omitempty"`
	PretrainedCache  []string      `json:"pretrained_cache,omitempty"`
	RecentError      string        `json:"recent_error,omitempty"`
	P2PSummary       string        `json:"p2p_summary,omitempty"`
}
type TrainingWorkerRegistration struct {
	NodeName        string            `json:"node_name"`
	Hostname        string            `json:"hostname"`
	Labels          map[string]string `json:"labels"`
	Hardware        TrainingHardware  `json:"hardware"`
	WorkerVersion   string            `json:"worker_version"`
	MaxParallelJobs int32             `json:"max_parallel_jobs"`
}
type TrainingWorkerCredential struct {
	Worker db.TrainingWorker `json:"worker"`
	Token  string            `json:"token"`
}

func trainingTokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func validTrainingWorkerInput(in TrainingWorkerRegistration) bool {
	computeType := trainingHardwareComputeType(in.Hardware)
	if len(strings.TrimSpace(in.NodeName)) == 0 || len(in.NodeName) > 120 || len(in.Hostname) > 255 || len(in.WorkerVersion) > 120 || in.MaxParallelJobs < 1 || in.MaxParallelJobs > 16 || len(in.Hardware.GPUs) > 16 || len(in.Hardware.OrderedIndices) != len(in.Hardware.GPUs) || len(in.Hardware.P2PMatrix) > 16 || in.Hardware.CPUCount < 0 || in.Hardware.CPUCount > 256 || (computeType == "gpu" && len(in.Hardware.GPUs) == 0) || (computeType == "cpu" && len(in.Hardware.GPUs) > 0) {
		return false
	}
	seen := map[int32]bool{}
	ids := map[string]bool{}
	for _, g := range in.Hardware.GPUs {
		if g.Index < 0 || g.UUID == "" || len(g.UUID) > 120 || g.MemoryBytes < 0 || g.FreeMemoryBytes < 0 || seen[g.Index] || ids[g.UUID] {
			return false
		}
		seen[g.Index] = true
		ids[g.UUID] = true
	}
	ordered := map[int32]bool{}
	for _, i := range in.Hardware.OrderedIndices {
		if !seen[i] || ordered[i] {
			return false
		}
		ordered[i] = true
	}
	if len(in.Hardware.P2PMatrix) != 0 && len(in.Hardware.P2PMatrix) != len(in.Hardware.GPUs) {
		return false
	}
	for _, row := range in.Hardware.P2PMatrix {
		if len(row) != len(in.Hardware.GPUs) {
			return false
		}
	}
	return true
}

func trainingHardwareComputeType(hw TrainingHardware) string {
	if hw.ComputeType == "cpu" {
		return "cpu"
	}
	if hw.ComputeType == "gpu" || len(hw.GPUs) > 0 {
		return "gpu"
	}
	return "cpu"
}

func (s *TrainingService) RegisterWorker(ctx context.Context, ws, actor pgtype.UUID, in TrainingWorkerRegistration) (TrainingWorkerCredential, error) {
	var out TrainingWorkerCredential
	if !validTrainingWorkerInput(in) {
		return out, ErrTrainingInvalid
	}
	token, e := trainingToken()
	if e != nil {
		return out, e
	}
	e = s.transaction(ctx, ws, func(q *db.Queries) error {
		var err error
		out, err = s.registerWorkerWithQueries(ctx, q, ws, in, token)
		return err
	})
	if e != nil {
		return TrainingWorkerCredential{}, e
	}
	out.Worker.TokenHash = ""
	out.Worker.TokenPrefix = ""
	out.Token = token
	return out, nil
}

func (s *TrainingService) registerWorkerWithQueries(ctx context.Context, q *db.Queries, ws pgtype.UUID, in TrainingWorkerRegistration, token string) (TrainingWorkerCredential, error) {
	labels, _ := json.Marshal(in.Labels)
	hardware, _ := json.Marshal(in.Hardware)
	row, err := q.CreateTrainingWorker(ctx, db.CreateTrainingWorkerParams{ID: dbid.NewV7(), WorkspaceID: ws, NodeName: strings.TrimSpace(in.NodeName), TokenHash: trainingTokenHash(token), TokenPrefix: token[:8], Labels: labels, MaxParallelJobs: in.MaxParallelJobs})
	if err != nil {
		return TrainingWorkerCredential{}, err
	}
	row.Hostname = RedactTrainingText(in.Hostname)
	row.Hardware = hardware
	row.GpuCount = int32(len(in.Hardware.GPUs))
	row.WorkerVersion = in.WorkerVersion
	row.UpdatedAt = trainingTime(s.now())
	worker, err := q.SaveTrainingWorker(ctx, db.SaveTrainingWorkerParams{WorkspaceID: ws, ID: row.ID, State: "pending", Hostname: row.Hostname, TokenHash: row.TokenHash, TokenPrefix: row.TokenPrefix, TokenGeneration: row.TokenGeneration, WorkerVersion: row.WorkerVersion, Labels: labels, Hardware: hardware, GpuCount: row.GpuCount, MaxParallelJobs: row.MaxParallelJobs})
	if err != nil {
		return TrainingWorkerCredential{}, err
	}
	worker.TokenHash = ""
	worker.TokenPrefix = ""
	return TrainingWorkerCredential{Worker: worker, Token: token}, nil
}

type TrainingWorkerListItem struct {
	Worker     db.TrainingWorker
	ActiveJobs int
}

func (s *TrainingService) ListWorkers(ctx context.Context, ws pgtype.UUID) ([]TrainingWorkerListItem, error) {
	rows, e := s.Queries.ListTrainingWorkers(ctx, ws)
	if e != nil {
		return nil, e
	}
	items := make([]TrainingWorkerListItem, 0, len(rows))
	for i := range rows {
		active, err := s.Queries.ListWorkerActiveTrainingJobs(ctx, db.ListWorkerActiveTrainingJobsParams{WorkspaceID: ws, WorkerID: rows[i].ID})
		if err != nil {
			return nil, err
		}
		used := map[int32]bool{}
		for _, job := range active {
			for _, index := range job.AllocatedGpuIndices {
				used[index] = true
			}
		}
		rows[i].Hardware = trainingHardwareAvailability(rows[i].Hardware, used)
		rows[i].TokenHash = ""
		rows[i].TokenPrefix = ""
		items = append(items, TrainingWorkerListItem{Worker: rows[i], ActiveJobs: len(active)})
	}
	return items, nil
}
func (s *TrainingService) Worker(ctx context.Context, ws, id pgtype.UUID) (TrainingWorkerListItem, error) {
	row, e := s.Queries.GetTrainingWorker(ctx, db.GetTrainingWorkerParams{WorkspaceID: ws, ID: id})
	if e != nil {
		return TrainingWorkerListItem{}, e
	}
	active, e := s.Queries.ListWorkerActiveTrainingJobs(ctx, db.ListWorkerActiveTrainingJobsParams{WorkspaceID: ws, WorkerID: row.ID})
	if e != nil {
		return TrainingWorkerListItem{}, e
	}
	used := map[int32]bool{}
	for _, job := range active {
		for _, index := range job.AllocatedGpuIndices {
			used[index] = true
		}
	}
	row.Hardware = trainingHardwareAvailability(row.Hardware, used)
	row.TokenHash = ""
	row.TokenPrefix = ""
	return TrainingWorkerListItem{Worker: row, ActiveJobs: len(active)}, nil
}

func trainingHardwareAvailability(raw []byte, used map[int32]bool) []byte {
	var hardware TrainingHardware
	if json.Unmarshal(raw, &hardware) != nil {
		return []byte(`{"gpus":[],"ordered_indices":[],"available_indices":[]}`)
	}
	hardware.AvailableIndices = make([]int32, 0, len(hardware.OrderedIndices))
	for _, index := range hardware.OrderedIndices {
		if !used[index] {
			hardware.AvailableIndices = append(hardware.AvailableIndices, index)
		}
	}
	raw, _ = json.Marshal(hardware)
	return raw
}
func redactTrainingHardware(raw []byte) []byte {
	var in TrainingHardware
	if json.Unmarshal(raw, &in) != nil {
		return []byte(`{"gpus":[],"ordered_indices":[]}`)
	}
	for i := range in.GPUs {
		in.GPUs[i].UUID = ""
	}
	b, _ := json.Marshal(in)
	return b
}
func (s *TrainingService) DrainWorker(ctx context.Context, ws, id pgtype.UUID, resume bool) (db.TrainingWorker, error) {
	var out db.TrainingWorker
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		w, e := q.LockTrainingWorker(ctx, db.LockTrainingWorkerParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return e
		}
		if w.State == "revoked" || w.State == "offline" {
			return ErrTrainingConflict
		}
		if resume {
			if w.State != "draining" {
				return ErrTrainingConflict
			}
			w.State = "active"
		} else {
			if w.State != "active" && w.State != "pending" {
				return ErrTrainingConflict
			}
			w.State = "draining"
		}
		out, e = saveTrainingWorker(ctx, q, w)
		return e
	})
	return out, e
}
func (s *TrainingService) RotateWorkerToken(ctx context.Context, ws, id pgtype.UUID) (TrainingWorkerCredential, error) {
	var out TrainingWorkerCredential
	token, e := trainingToken()
	if e != nil {
		return out, e
	}
	e = s.transaction(ctx, ws, func(q *db.Queries) error {
		w, e := q.LockTrainingWorker(ctx, db.LockTrainingWorkerParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return e
		}
		if w.State == "revoked" {
			return ErrTrainingConflict
		}
		w.TokenHash = trainingTokenHash(token)
		w.TokenPrefix = token[:8]
		w.TokenGeneration++
		out.Worker, e = saveTrainingWorker(ctx, q, w)
		return e
	})
	if e != nil {
		return TrainingWorkerCredential{}, e
	}
	out.Worker.TokenHash = ""
	out.Worker.TokenPrefix = ""
	out.Token = token
	return out, nil
}
func (s *TrainingService) RevokeWorker(ctx context.Context, ws, id pgtype.UUID) (db.TrainingWorker, error) {
	var out db.TrainingWorker
	changed := []db.TrainingJob{}
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		w, e := q.LockTrainingWorker(ctx, db.LockTrainingWorkerParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return e
		}
		jobs, e := q.LockWorkerActiveTrainingJobs(ctx, db.LockWorkerActiveTrainingJobsParams{WorkspaceID: ws, WorkerID: id})
		if e != nil {
			return e
		}
		for _, j := range jobs {
			if trainingActive(j.Status) {
				j.Status = "cancelling"
				j.CancelReason = "worker_revoked"
				j.CancelRequestedAt = trainingTime(s.now())
				j.ExecutionTokenHash = ""
				j.ExecutionTokenExpiresAt = pgtype.Timestamptz{}
				j.LeaseUntil = trainingTime(s.now())
				j.AllocatedGpuIndices = []int32{}
				j.AllocatedGpuUuids = []string{}
				j.Version++
				saved, e := saveTrainingJob(ctx, q, j)
				if e != nil {
					return e
				}
				changed = append(changed, saved)
			}
		}
		w.State = "revoked"
		w.RevokedAt = trainingTime(s.now())
		w.TokenGeneration++
		w.TokenHash = trainingTokenHash(uuid.NewString())
		out, e = saveTrainingWorker(ctx, q, w)
		return e
	})
	if e == nil {
		for _, job := range changed {
			s.publish(job, true)
		}
	}
	return out, e
}

func (s *TrainingService) AuthenticateWorker(ctx context.Context, id pgtype.UUID, generation int32, token string) (db.TrainingWorker, error) {
	if len(token) < 32 || len(token) > 256 {
		return db.TrainingWorker{}, ErrTrainingUnauthorized
	}
	w, e := s.Queries.AuthenticateTrainingWorker(ctx, db.AuthenticateTrainingWorkerParams{ID: id, TokenHash: trainingTokenHash(token), TokenGeneration: generation})
	if e != nil {
		return db.TrainingWorker{}, ErrTrainingUnauthorized
	}
	return w, nil
}

// AuthenticateTrainingExecution validates a short-lived per-job transport token.
func (s *TrainingService) AuthenticateTrainingExecution(ctx context.Context, jobID pgtype.UUID, token string) (db.TrainingJob, error) {
	if len(token) < 32 || len(token) > 256 {
		return db.TrainingJob{}, ErrTrainingUnauthorized
	}
	job, err := s.Queries.AuthenticateTrainingExecution(ctx, jobID)
	if err != nil || subtle.ConstantTimeCompare([]byte(job.ExecutionTokenHash), []byte(trainingTokenHash(token))) != 1 {
		return db.TrainingJob{}, ErrTrainingUnauthorized
	}
	return job, nil
}
func (s *TrainingService) Heartbeat(ctx context.Context, ws, id pgtype.UUID, in TrainingWorkerRegistration) (db.TrainingWorker, error) {
	var out db.TrainingWorker
	if !validTrainingWorkerInput(in) {
		return out, ErrTrainingInvalid
	}
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		w, e := q.LockTrainingWorker(ctx, db.LockTrainingWorkerParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return e
		}
		if w.State == "revoked" {
			return ErrTrainingUnauthorized
		}
		labels, _ := json.Marshal(in.Labels)
		hardware, _ := json.Marshal(in.Hardware)
		if w.State != "draining" {
			w.State = "active"
		}
		w.Hostname = RedactTrainingText(in.Hostname)
		w.Hardware = hardware
		w.Labels = labels
		w.GpuCount = int32(len(in.Hardware.GPUs))
		w.WorkerVersion = in.WorkerVersion
		w.MaxParallelJobs = in.MaxParallelJobs
		w.LastHeartbeatAt = trainingTime(s.now())
		out, e = saveTrainingWorker(ctx, q, w)
		return e
	})
	return out, e
}

func trainingMatchesSelector(want, have map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}
func trainingMinMemory(r trainingrecipe.Recipe) int64 {
	if r.Resources.DeviceType == "cpu" {
		return 0
	}
	if r.ModelSpec == "yolo11l" || r.ModelSpec == "yolov8l" {
		return 16 << 30
	}
	if r.ModelSpec == "yolo11m" || r.ModelSpec == "yolov8m" {
		return 12 << 30
	}
	return 8 << 30
}
func allocateTrainingGPUs(hw TrainingHardware, used []int32, r trainingrecipe.Recipe, labels map[string]string) ([]int32, []string, bool) {
	if trainingHardwareComputeType(hw) != "gpu" || !trainingMatchesSelector(r.Resources.NodeSelector, labels) || int32(len(hw.GPUs)) < r.Resources.GPUCount {
		return nil, nil, false
	}
	byIndex := map[int32]TrainingGPU{}
	for _, g := range hw.GPUs {
		byIndex[g.Index] = g
	}
	occupied := map[int32]bool{}
	for _, i := range used {
		occupied[i] = true
	}
	need := int(r.Resources.GPUCount)
	for start := 0; start+need <= len(hw.OrderedIndices); start++ {
		indices := append([]int32(nil), hw.OrderedIndices[start:start+need]...)
		ok := true
		ids := make([]string, 0, need)
		for _, index := range indices {
			g, exists := byIndex[index]
			if !exists || occupied[index] || g.FreeMemoryBytes < trainingMinMemory(r) {
				ok = false
				break
			}
			ids = append(ids, g.UUID)
		}
		if ok && need > 1 {
			if len(hw.P2PMatrix) != len(hw.OrderedIndices) {
				ok = false
			}
			for left := start; ok && left < start+need; left++ {
				for right := left + 1; right < start+need; right++ {
					if left >= len(hw.P2PMatrix) || right >= len(hw.P2PMatrix[left]) || !hw.P2PMatrix[left][right] || !hw.P2PMatrix[right][left] {
						ok = false
						break
					}
				}
			}
		}
		if ok {
			return indices, ids, true
		}
	}
	return nil, nil, false
}

func trainingRequestedCPU(r trainingrecipe.Recipe) int32 {
	if r.Resources.DeviceType != "cpu" {
		return 0
	}
	if r.Resources.CPUCount < 1 {
		return 4
	}
	return r.Resources.CPUCount
}

func allocateTrainingResources(hw TrainingHardware, used []int32, usedCPU int32, r trainingrecipe.Recipe, labels map[string]string) ([]int32, []string, bool) {
	if !trainingMatchesSelector(r.Resources.NodeSelector, labels) {
		return nil, nil, false
	}
	if r.Resources.DeviceType == "cpu" {
		if trainingHardwareComputeType(hw) != "cpu" {
			return nil, nil, false
		}
		requestedCPU := trainingRequestedCPU(r)
		if hw.CPUCount < requestedCPU {
			return nil, nil, false
		}
		if usedCPU+requestedCPU > hw.CPUCount {
			return nil, nil, false
		}
		// CPU concurrency is governed by the worker's max_parallel_jobs. There
		// are no physical GPU slots to encode in the existing job contract.
		return []int32{}, []string{}, true
	}
	return allocateTrainingGPUs(hw, used, r, labels)
}

type TrainingClaimResult struct {
	Job            db.TrainingJob `json:"job"`
	ClaimToken     string         `json:"claim_token"`
	ExecutionToken string         `json:"execution_token"`
}

func (s *TrainingService) ClaimJob(ctx context.Context, ws, workerID pgtype.UUID) (TrainingClaimResult, error) {
	var out TrainingClaimResult
	e := s.transaction(ctx, ws, func(q *db.Queries) error {
		w, e := q.LockTrainingWorker(ctx, db.LockTrainingWorkerParams{WorkspaceID: ws, ID: workerID})
		if e != nil {
			return e
		}
		if w.State != "active" || !w.LastHeartbeatAt.Valid || s.now().Sub(w.LastHeartbeatAt.Time) > trainingOfflineAfter {
			return ErrTrainingConflict
		}
		active, e := q.ListWorkerActiveTrainingJobs(ctx, db.ListWorkerActiveTrainingJobsParams{WorkspaceID: ws, WorkerID: workerID})
		if e != nil {
			return e
		}
		if len(active) >= int(w.MaxParallelJobs) {
			return pgx.ErrNoRows
		}
		var hw TrainingHardware
		var labels map[string]string
		if json.Unmarshal(w.Hardware, &hw) != nil || json.Unmarshal(w.Labels, &labels) != nil {
			return ErrTrainingInvalid
		}
		jobs, e := q.LockTrainingQueue(ctx, ws)
		if e != nil {
			return e
		}
		sort.SliceStable(jobs, func(i, j int) bool {
			if jobs[i].Priority != jobs[j].Priority {
				return jobs[i].Priority > jobs[j].Priority
			}
			return jobs[i].CreatedAt.Time.Before(jobs[j].CreatedAt.Time)
		})
		for _, j := range jobs {
			var r trainingrecipe.Recipe
			if json.Unmarshal(j.Recipe, &r) != nil {
				continue
			}
			used := []int32{}
			usedCPU := int32(0)
			for _, a := range active {
				used = append(used, a.AllocatedGpuIndices...)
				var activeRecipe trainingrecipe.Recipe
				if json.Unmarshal(a.Recipe, &activeRecipe) == nil {
					usedCPU += trainingRequestedCPU(activeRecipe)
				}
			}
			indices, uuids, ok := allocateTrainingResources(hw, used, usedCPU, r, labels)
			if !ok {
				continue
			}
			claimUUID := uuid.New()
			execution, e := trainingToken()
			if e != nil {
				return e
			}
			j.Status = "claimed"
			j.Version++
			j.WorkerID = workerID
			j.ClaimToken = pgtype.UUID{Bytes: claimUUID, Valid: true}
			j.AllocatedGpuIndices = indices
			j.AllocatedGpuUuids = uuids
			j.LeaseUntil = trainingTime(s.now().Add(trainingLeaseDuration))
			j.ExecutionTokenHash = trainingTokenHash(execution)
			j.ExecutionTokenExpiresAt = trainingTime(s.now().Add(trainingExecutionDuration))
			saved, e := saveTrainingJob(ctx, q, j)
			if e != nil {
				return e
			}
			w.LastClaimAt = trainingTime(s.now())
			if _, e = saveTrainingWorker(ctx, q, w); e != nil {
				return e
			}
			out = TrainingClaimResult{Job: safeTrainingJob(saved), ClaimToken: claimUUID.String(), ExecutionToken: execution}
			return nil
		}
		return pgx.ErrNoRows
	})
	if e != nil {
		return TrainingClaimResult{}, e
	}
	s.publish(out.Job, true)
	return out, nil
}

func safeTrainingJob(j db.TrainingJob) db.TrainingJob {
	j.ExecutionTokenHash = ""
	j.ClaimToken = pgtype.UUID{}
	j.ErrorMessage = RedactTrainingText(j.ErrorMessage)
	return j
}
func (s *TrainingService) RenewLease(ctx context.Context, ws pgtype.UUID, c TrainingClaim) (db.TrainingJob, error) {
	return s.mutateJob(ctx, ws, c.JobID, func(_ *db.Queries, j *db.TrainingJob) error {
		if e := s.validateClaim(*j, c); e != nil {
			return e
		}
		j.LeaseUntil = trainingTime(s.now().Add(trainingLeaseDuration))
		if !j.ExecutionTokenExpiresAt.Valid || j.ExecutionTokenExpiresAt.Time.Before(s.now().Add(trainingExecutionDuration)) {
			j.ExecutionTokenExpiresAt = trainingTime(s.now().Add(trainingExecutionDuration))
		}
		return nil
	})
}

func (s *TrainingService) ReclaimExpired(ctx context.Context) error {
	if s.Queries == nil || s.TxStarter == nil {
		return nil
	}
	workspaces, e := s.Queries.ListTrainingWorkspacesNeedingReclaim(ctx)
	if e != nil {
		return e
	}
	changed := []db.TrainingJob{}
	for _, workspaceID := range workspaces {
		err := s.transaction(ctx, workspaceID, func(q *db.Queries) error {
			workerIDs, err := q.ListTrainingReclaimWorkerIDsForWorkspace(ctx, workspaceID)
			if err != nil {
				return err
			}
			lockedWorkers := make(map[pgtype.UUID]db.TrainingWorker, len(workerIDs))
			for _, workerID := range workerIDs {
				worker, lockErr := q.LockTrainingWorker(ctx, db.LockTrainingWorkerParams{WorkspaceID: workspaceID, ID: workerID})
				if errors.Is(lockErr, pgx.ErrNoRows) {
					continue
				}
				if lockErr != nil {
					return lockErr
				}
				lockedWorkers[workerID] = worker
			}
			for id, worker := range lockedWorkers {
				lastSeen := worker.RegisteredAt.Time
				if worker.LastHeartbeatAt.Valid {
					lastSeen = worker.LastHeartbeatAt.Time
				}
				if worker.State != "revoked" && (worker.State == "active" || worker.State == "pending") && lastSeen.Before(s.now().Add(-trainingOfflineAfter)) {
					worker.State = "offline"
					lockedWorkers[id], err = saveTrainingWorker(ctx, q, worker)
					if err != nil {
						return err
					}
				}
			}
			jobs, err := q.LockExpiredTrainingJobsForWorkspace(ctx, workspaceID)
			if err != nil {
				return err
			}
			for _, j := range jobs {
				if j.Status == "cancelling" {
					if worker, ok := lockedWorkers[j.WorkerID]; ok && worker.State != "revoked" {
						worker.State = "offline"
						lockedWorkers[j.WorkerID], err = saveTrainingWorker(ctx, q, worker)
						if err != nil {
							return err
						}
					}
					j.Status = "cancelled"
					releaseTrainingJob(&j, s.now())
				} else {
					j.AttemptCount++
					if j.AttemptCount >= j.MaxAttempts {
						j.Status = "failed"
						j.ErrorCode = "lease_expired"
						j.ErrorMessage = "worker lease expired"
						releaseTrainingJob(&j, s.now())
					} else {
						j.Status = "queued"
						j.WorkerID = pgtype.UUID{}
						j.ClaimToken = pgtype.UUID{}
						j.LeaseUntil = pgtype.Timestamptz{}
						j.ExecutionTokenHash = ""
						j.ExecutionTokenExpiresAt = pgtype.Timestamptz{}
						j.AllocatedGpuIndices = []int32{}
						j.AllocatedGpuUuids = []string{}
					}
				}
				j.Version++
				jobUploads, uploadErr := q.ListTrainingArtifactUploads(ctx, db.ListTrainingArtifactUploadsParams{WorkspaceID: workspaceID, JobID: j.ID})
				if uploadErr != nil {
					return uploadErr
				}
				for _, listed := range jobUploads {
					if listed.State == "cancelled" || listed.State == "expired" {
						continue
					}
					upload, lockErr := q.LockTrainingArtifactUpload(ctx, db.LockTrainingArtifactUploadParams{WorkspaceID: workspaceID, ID: listed.ID})
					if lockErr != nil {
						return lockErr
					}
					if upload.State == "cancelled" || upload.State == "expired" {
						continue
					}
					if uploadErr = q.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{ID: upload.ID, WorkspaceID: workspaceID, StoreID: upload.StoreID, ObjectKey: upload.ObjectKey, BackendUploadID: upload.BackendUploadID, NotBefore: trainingTime(s.now().Add(30 * 24 * time.Hour))}); uploadErr != nil {
						return uploadErr
					}
					if _, uploadErr = q.SaveTrainingArtifactUpload(ctx, db.SaveTrainingArtifactUploadParams{WorkspaceID: workspaceID, ID: upload.ID, State: "expired", BackendUploadID: upload.BackendUploadID, CompletedAt: upload.CompletedAt, CleanedAt: upload.CleanedAt}); uploadErr != nil {
						return uploadErr
					}
				}
				saved, saveErr := saveTrainingJob(ctx, q, j)
				if saveErr != nil {
					return saveErr
				}
				changed = append(changed, saved)
			}
			uploads, err := q.LockExpiredTrainingUploadsForWorkspace(ctx, workspaceID)
			if err != nil {
				return err
			}
			for _, upload := range uploads {
				if err = q.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{ID: upload.ID, WorkspaceID: upload.WorkspaceID, StoreID: upload.StoreID, ObjectKey: upload.ObjectKey, BackendUploadID: upload.BackendUploadID, NotBefore: trainingTime(s.now().Add(30 * 24 * time.Hour))}); err != nil {
					return err
				}
				if _, err = q.SaveTrainingArtifactUpload(ctx, db.SaveTrainingArtifactUploadParams{WorkspaceID: workspaceID, ID: upload.ID, State: "expired", BackendUploadID: upload.BackendUploadID, CompletedAt: upload.CompletedAt, CleanedAt: upload.CleanedAt}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	for _, job := range changed {
		s.publish(job, true)
	}
	return nil
}

var _ = errors.Is
