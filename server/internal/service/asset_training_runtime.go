package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/trainingexec"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Tick is a durable reconciliation step. The scheduler only wakes it; run
// rows, fencing leases and the executor's idempotent job ID own recovery.
func (s *AssetTrainingService) Tick(ctx context.Context) (int, error) {
	processed := 0
	for _, id := range s.RunnerIDs() {
		n, err := s.TickRunner(ctx, id)
		processed += n
		if err != nil {
			return processed, err
		}
	}
	return processed, nil
}
func (s *AssetTrainingService) RunnerIDs() []string {
	ids := make([]string, 0, len(s.Executors))
	for id := range s.Executors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
func (s *AssetTrainingService) TickRunner(ctx context.Context, id string) (int, error) {
	executor, ok := s.Executors[id]
	if !ok {
		return 0, ErrAssetStorageDisabled
	}
	processed := 0
	for range 4 {
		run, err := s.Queries.ClaimAssetTrainingRun(ctx, db.ClaimAssetTrainingRunParams{RunnerID: id, LeaseToken: dbid.NewV7()})
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return processed, err
		}
		if err = s.reconcileTraining(ctx, run, executor); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return processed, err
		}
		if err == nil && s.OnChanged != nil {
			var inputs []TrainingInput
			if json.Unmarshal(run.Inputs, &inputs) == nil && len(inputs) > 0 {
				s.OnChanged(run.WorkspaceID.String(), inputs[0].AssetID)
			}
		}
		processed++
	}
	return processed, nil
}
func (s *AssetTrainingService) saveTraining(ctx context.Context, q *db.Queries, run db.AssetTrainingRun, next, code string) error {
	_, err := q.SaveAssetTrainingProgress(ctx, db.SaveAssetTrainingProgressParams{WorkspaceID: run.WorkspaceID, ID: run.ID, LeaseToken: run.LeaseToken, ExpectedState: run.State, NextState: next, JobID: run.JobID, Result: run.Result, OutputDeclaration: run.OutputDeclaration, ErrorCode: code, ExecutorState: run.ExecutorState, ExecutorObservedAt: run.ExecutorObservedAt})
	return err
}
func (s *AssetTrainingService) requestTrainingCancellation(ctx context.Context, run db.AssetTrainingRun, reason string) error {
	_, err := s.Queries.RequestLeasedTrainingCancellation(ctx, db.RequestLeasedTrainingCancellationParams{
		WorkspaceID: run.WorkspaceID, ID: run.ID, LeaseToken: run.LeaseToken, ExpectedState: run.State, Reason: reason,
	})
	return err
}
func (s *AssetTrainingService) trainingLease(ctx context.Context, run db.AssetTrainingRun) (context.Context, func()) {
	op, cancel := context.WithCancel(ctx)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-op.Done():
				return
			case <-ticker.C:
				_, err := s.Queries.RenewAssetTrainingLease(op, db.RenewAssetTrainingLeaseParams{WorkspaceID: run.WorkspaceID, ID: run.ID, LeaseToken: run.LeaseToken, State: run.State})
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return op, func() { close(stop); cancel(); <-done }
}
func (s *AssetTrainingService) reconcileTraining(parent context.Context, run db.AssetTrainingRun, executor trainingexec.Executor) error {
	ctx, release := s.trainingLease(parent, run)
	defer release()
	var spec TrainingSpec
	if json.Unmarshal(run.Spec, &spec) != nil && run.State != "cancelling" {
		return s.requestTrainingCancellation(ctx, run, "invalid_snapshot")
	}
	work := filepath.Join(s.Root, run.ID.String())
	request := trainingexec.Request{Version: 1, RunID: run.ID.String(), SpecDigest: run.SpecDigest, JobID: run.JobID, WorkDirectory: work, OutputDirectory: filepath.Join(work, "outputs"), Spec: run.Spec}
	request.PlanDigest = run.PlanDigest.String
	if run.ProcessID.Valid && run.State != "cancelling" {
		var fixed ProcessTrainingRunContext
		if json.Unmarshal(run.ProcessContext, &fixed) != nil {
			return s.requestTrainingCancellation(ctx, run, "invalid_snapshot")
		}
		request.Resources = &fixed.Resources
		request.StopConditions = fixed.StopConditions
	}
	if run.State == "cancelling" {
		if run.ProcessID.Valid {
			return s.reconcileProcessTrainingCancellation(ctx, run, executor, request)
		}
		request.Operation = "cancel"
		response, err := executor.Call(ctx, request)
		if err != nil {
			return s.saveTraining(ctx, s.Queries, run, "cancelling", "executor_unavailable")
		}
		if !matchingTrainingJob(run, response) {
			return s.saveTraining(ctx, s.Queries, run, "cancelling", "executor_protocol")
		}
		if response.State != "cancelled" && response.State != "succeeded" && response.State != "failed" {
			return s.saveTraining(ctx, s.Queries, run, "cancelling", "cancellation_pending")
		}
		terminal := "failed"
		if run.CancelReason == "user_requested" || run.CancelReason == "workspace_deleted" {
			terminal = "cancelled"
		}
		if err = s.saveTraining(ctx, s.Queries, run, terminal, run.CancelReason); err != nil {
			return err
		}
		return s.Queries.PruneDeletedWorkspaceTrainingRun(ctx, run.ID)
	}
	if normalizeTrainingSpec(&spec, executor.Descriptor()) != nil || trainingHash(trainingJSON(spec)) != run.SpecDigest {
		return s.requestTrainingCancellation(ctx, run, "invalid_snapshot")
	}
	request.Spec = trainingJSON(spec)
	var inputs []TrainingInput
	err := s.transaction(ctx, run.WorkspaceID, run.ActorID, func(q *db.Queries, _ db.Member) (err error) {
		inputs, err = s.currentTrainingInputs(ctx, q, run)
		return err
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrAssetConflict) || errors.Is(err, ErrAssetStorageDisabled) || errors.Is(err, ErrOntologyExtractionConflict) {
			return s.requestTrainingCancellation(ctx, run, "authorization_lost")
		}
		return err
	}
	if time.Since(run.CreatedAt.Time) > time.Duration(spec.TimeoutSeconds)*time.Second {
		return s.requestTrainingCancellation(ctx, run, "timeout")
	}
	for _, in := range inputs {
		request.Inputs = append(request.Inputs, trainingexec.Input{Role: in.Role, Directory: filepath.Join(work, "inputs", in.Role), ManifestDigest: in.ManifestDigest})
	}
	switch run.State {
	case "queued":
		return s.saveTraining(ctx, s.Queries, run, "preparing", "")
	case "preparing":
		if run.ProcessID.Valid && run.DispatchAttempted {
			if err = trainingOutputDirectory(work); err != nil {
				return s.saveTraining(ctx, s.Queries, run, "preparing", "output_unavailable")
			}
			request.Operation = "status"
			response, lookupErr := executor.Call(ctx, request)
			if lookupErr != nil {
				return s.saveTraining(ctx, s.Queries, run, "preparing", "executor_result_unknown")
			}
			if !trainingexec.StatusAbsent(request, response) {
				return s.applyTrainingResponse(ctx, run, response)
			}
		}
		if err = s.materializeTraining(ctx, run, inputs); err != nil {
			if errors.Is(err, assetstore.ErrIntegrity) || errors.Is(err, ErrAssetConflict) || errors.Is(err, ErrAssetInvalid) {
				return s.requestTrainingCancellation(ctx, run, "input_integrity")
			}
			return s.saveTraining(ctx, s.Queries, run, "preparing", "input_unavailable")
		}
		// Materialization can outlive membership or approval. Recheck at dispatch.
		lostLease := false
		if err = s.transaction(ctx, run.WorkspaceID, run.ActorID, func(q *db.Queries, _ db.Member) error {
			current, err := q.LockAssetTrainingRun(ctx, db.LockAssetTrainingRunParams{WorkspaceID: run.WorkspaceID, ID: run.ID})
			if err != nil {
				return err
			}
			if current.State != run.State || current.LeaseToken != run.LeaseToken || !current.LeaseUntil.Time.After(time.Now()) {
				lostLease = true
				return ErrAssetConflict
			}
			_, err = s.currentTrainingInputs(ctx, q, run)
			if err == nil && run.ProcessID.Valid {
				_, err = q.MarkProcessTrainingDispatch(ctx, db.MarkProcessTrainingDispatchParams{WorkspaceID: run.WorkspaceID, ID: run.ID, LeaseToken: run.LeaseToken})
				lostLease = errors.Is(err, pgx.ErrNoRows)
			}
			return err
		}); err != nil {
			if lostLease {
				return nil
			}
			if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrAssetConflict) || errors.Is(err, ErrAssetStorageDisabled) || errors.Is(err, ErrOntologyExtractionConflict) {
				return s.requestTrainingCancellation(ctx, run, "authorization_lost")
			}
			return err
		}
		request.Operation = "ensure"
	case "running":
		request.Operation = "status"
		if run.ProcessID.Valid {
			if err = trainingOutputDirectory(work); err != nil {
				return s.saveTraining(ctx, s.Queries, run, run.State, "output_unavailable")
			}
		}
	case "collecting":
		if run.ProcessID.Valid {
			if err = trainingOutputDirectory(work); err != nil {
				return s.saveTraining(ctx, s.Queries, run, run.State, "output_unavailable")
			}
			request.Operation = "status"
			response, lookupErr := executor.Call(ctx, request)
			if lookupErr != nil {
				return s.saveTraining(ctx, s.Queries, run, run.State, "executor_result_unknown")
			}
			var prior trainingexec.Response
			if json.Unmarshal(run.Result, &prior) != nil || !matchingTrainingJob(run, response) || !bytes.Equal(trainingJSON(prior), trainingJSON(response)) {
				return s.saveTraining(ctx, s.Queries, run, run.State, "terminal_result_changed")
			}
			observeTrainingJob(&run, response)
		}
		err = s.collectTraining(ctx, run, spec, inputs)
		if err == nil {
			return nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			if run.ProcessID.Valid {
				return s.saveTraining(ctx, s.Queries, run, run.State, "output_unavailable")
			}
			// Execution cache is disposable. A persistent adapter must be able to
			// stage the same terminal outputs after node cache loss.
			if err = trainingOutputDirectory(work); err != nil {
				return s.saveTraining(ctx, s.Queries, run, "collecting", "output_unavailable")
			}
			request.Operation = "status"
			response, e := executor.Call(ctx, request)
			if e != nil {
				return s.saveTraining(ctx, s.Queries, run, "collecting", "executor_unavailable")
			}
			var prior trainingexec.Response
			if json.Unmarshal(run.Result, &prior) != nil || trainingexec.ValidateResponse(response) != nil || !bytes.Equal(trainingJSON(prior), trainingJSON(response)) {
				return s.requestTrainingCancellation(ctx, run, "executor_protocol")
			}
			return s.saveTraining(ctx, s.Queries, run, "collecting", "")
		}
		if errors.Is(err, assetstore.ErrIntegrity) || errors.Is(err, ErrAssetConflict) || errors.Is(err, ErrAssetInvalid) || errors.Is(err, ErrAssetQuota) || errors.Is(err, trainingexec.ErrProtocol) {
			return s.requestTrainingCancellation(ctx, run, "output_integrity")
		}
		return s.saveTraining(ctx, s.Queries, run, "collecting", "output_unavailable")
	default:
		return ErrAssetInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	response, err := executor.Call(ctx, request)
	if err != nil {
		if run.ProcessID.Valid {
			return s.saveTraining(ctx, s.Queries, run, run.State, "executor_result_unknown")
		}
		return s.saveTraining(ctx, s.Queries, run, run.State, "executor_unavailable")
	}
	return s.applyTrainingResponse(ctx, run, response)
}

func (s *AssetTrainingService) applyTrainingResponse(ctx context.Context, run db.AssetTrainingRun, response trainingexec.Response) error {
	if !matchingTrainingJob(run, response) {
		return s.requestTrainingCancellation(ctx, run, "executor_protocol")
	}
	if run.ProcessID.Valid {
		observeTrainingJob(&run, response)
	} else {
		run.JobID = response.JobID
	}
	run.Result = trainingJSON(response)
	next := "running"
	switch response.State {
	case "succeeded":
		next = "collecting"
	case "failed":
		next = "failed"
	case "cancelled":
		next = "cancelled"
	}
	return s.saveTraining(ctx, s.Queries, run, next, "")
}

func matchingTrainingJob(run db.AssetTrainingRun, response trainingexec.Response) bool {
	return trainingexec.ValidateResponse(response) == nil && (run.JobID == "" || response.JobID == run.JobID)
}

func observeTrainingJob(run *db.AssetTrainingRun, response trainingexec.Response) {
	run.JobID = response.JobID
	run.ExecutorState = response.State
	run.ExecutorObservedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
}

func (s *AssetTrainingService) reconcileProcessTrainingCancellation(ctx context.Context, run db.AssetTrainingRun, executor trainingexec.Executor, request trainingexec.Request) error {
	request.Operation = "cancel"
	response, err := executor.Call(ctx, request)
	if err != nil {
		return s.saveTraining(ctx, s.Queries, run, run.State, "executor_result_unknown")
	}
	if !matchingTrainingJob(run, response) {
		return s.saveTraining(ctx, s.Queries, run, run.State, "executor_protocol")
	}
	if run.ExecutorState == "succeeded" && response.State != "succeeded" {
		return s.saveTraining(ctx, s.Queries, run, run.State, "terminal_result_changed")
	}
	terminal, code := "failed", run.CancelReason
	switch response.State {
	case "cancelled":
		if run.CancelReason == "user_requested" || run.CancelReason == "workspace_deleted" {
			terminal = "cancelled"
		}
	case "succeeded", "failed":
		request.Operation, request.JobID = "status", response.JobID
		if err = trainingOutputDirectory(request.WorkDirectory); err != nil {
			return s.saveTraining(ctx, s.Queries, run, run.State, "output_unavailable")
		}
		status, err := executor.Call(ctx, request)
		if err != nil || !matchingTrainingJob(run, status) || status.JobID != response.JobID || status.State != response.State {
			return s.saveTraining(ctx, s.Queries, run, run.State, "executor_result_unknown")
		}
		code = "cancellation_too_late"
	default:
		observeTrainingJob(&run, response)
		return s.saveTraining(ctx, s.Queries, run, run.State, "cancellation_pending")
	}
	observeTrainingJob(&run, response)
	if err := s.saveTraining(ctx, s.Queries, run, terminal, code); err != nil {
		return err
	}
	return s.Queries.PruneDeletedWorkspaceTrainingRun(ctx, run.ID)
}

func trainingRoot(dir string) (*os.Root, error) {
	if !filepath.IsAbs(dir) {
		return nil, ErrAssetInvalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&0077 != 0 {
		return nil, ErrAssetInvalid
	}
	return os.OpenRoot(dir)
}

func trainingOutputDirectory(work string) error {
	root, err := trainingRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.MkdirAll("outputs", 0700)
}
func trainingSource(root *os.Root, name string) (*os.File, error) {
	if name == "." || path.IsAbs(name) || path.Clean(name) != name || strings.HasPrefix(name, "../") || strings.ContainsAny(name, "\\:\x00") || name == ".." || name == "" {
		return nil, ErrAssetInvalid
	}
	current := ""
	for _, part := range strings.Split(name, "/") {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrAssetInvalid
		}
	}
	f, err := openTrainingSource(root, name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, ErrAssetInvalid
	}
	return f, nil
}

type trainingContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r trainingContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func trainingCopy(ctx context.Context, w io.Writer, r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), trainingContextReader{ctx, r})
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func (s *AssetTrainingService) materializeTraining(ctx context.Context, run db.AssetTrainingRun, inputs []TrainingInput) error {
	root, err := trainingRoot(filepath.Join(s.Root, run.ID.String()))
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.MkdirAll("outputs", 0700); err != nil {
		return err
	}
	for _, in := range inputs {
		for _, file := range in.Files {
			if file.SizeBytes == nil || ValidateAssetImportFile(file.AssetFileInput) != nil {
				return ErrAssetInvalid
			}
			name := path.Join("inputs", in.Role, file.RelativePath)
			if err = root.MkdirAll(path.Dir(name), 0700); err != nil {
				return err
			}
			if cached, e := trainingSource(root, name); e == nil {
				digest, n, e := trainingCopy(ctx, io.Discard, io.LimitReader(cached, *file.SizeBytes+1))
				cached.Close()
				if e == nil && n == *file.SizeBytes && digest == file.SHA256 {
					continue
				}
				if e != nil {
					return e
				}
				return assetstore.ErrIntegrity
			} else if !errors.Is(e, fs.ErrNotExist) {
				return e
			}
			asset, err := util.ParseUUID(in.AssetID)
			if err != nil {
				return err
			}
			version, err := util.ParseUUID(in.VersionID)
			if err != nil {
				return err
			}
			id, err := util.ParseUUID(file.ID)
			if err != nil {
				return err
			}
			grant, err := s.Transfers.AuthorizeFile(ctx, run.WorkspaceID, asset, version, id, run.ActorID)
			if err != nil {
				return err
			}
			if err = root.MkdirAll("staging/"+in.Role, 0700); err != nil {
				return err
			}
			tmp := "staging/" + in.Role + "/" + file.ID + ".partial"
			out, err := openTrainingPartial(root, tmp)
			if err != nil {
				return err
			}
			info, err := out.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Size() > *file.SizeBytes {
				out.Close()
				return assetstore.ErrIntegrity
			}
			offset := info.Size()
			if offset < *file.SizeBytes {
				reader, e := s.Transfers.OpenFile(ctx, grant, &assetstore.ByteRange{Offset: offset, Length: *file.SizeBytes - offset})
				if e != nil {
					out.Close()
					return e
				}
				_, e = out.Seek(offset, io.SeekStart)
				if e == nil {
					_, _, e = trainingCopy(ctx, out, io.LimitReader(reader, *file.SizeBytes-offset+1))
				}
				reader.Close()
				err = errors.Join(e, out.Sync())
				if err != nil {
					out.Close()
					return err
				}
			}
			_, err = out.Seek(0, io.SeekStart)
			if err != nil {
				out.Close()
				return err
			}
			digest, n, copyErr := trainingCopy(ctx, io.Discard, io.LimitReader(out, *file.SizeBytes+1))
			err = errors.Join(copyErr, out.Sync(), out.Close())
			if err != nil {
				return err
			}
			if digest != file.SHA256 || n != *file.SizeBytes {
				return assetstore.ErrIntegrity
			}
			if err = root.Rename(tmp, name); err != nil {
				return err
			}
		}
	}
	return nil
}
