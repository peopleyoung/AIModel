-- name: CreateTrainingJob :one
INSERT INTO training_job (id, workspace_id, project_id, operation_id, status, auto_queue, title, recipe, recipe_digest, dataset_asset_id, dataset_version_id, dataset_manifest_digest, base_model_asset_id, base_model_version_id, created_by, created_by_type, chat_session_id, issue_id, confirmed_by, confirmed_at, total_epochs, result)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(project_id), sqlc.arg(operation_id), sqlc.arg(status), sqlc.arg(auto_queue), sqlc.arg(title), sqlc.arg(recipe), sqlc.arg(recipe_digest), sqlc.arg(dataset_asset_id), sqlc.arg(dataset_version_id), sqlc.arg(dataset_manifest_digest), sqlc.arg(base_model_asset_id), sqlc.arg(base_model_version_id), sqlc.arg(created_by), sqlc.arg(created_by_type), sqlc.arg(chat_session_id), sqlc.arg(issue_id), sqlc.arg(confirmed_by), sqlc.arg(confirmed_at), sqlc.arg(total_epochs), sqlc.arg(result))
RETURNING *;

-- name: GetTrainingJob :one
SELECT * FROM training_job WHERE workspace_id = $1 AND id = $2;

-- name: LockTrainingJob :one
SELECT * FROM training_job WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: GetTrainingJobByOperation :one
SELECT * FROM training_job WHERE workspace_id=$1 AND operation_id=$2;

-- name: ListTrainingJobs :many
SELECT j.* FROM training_job j
LEFT JOIN asset a ON a.workspace_id=j.workspace_id AND a.id=j.dataset_asset_id
LEFT JOIN asset_version v ON v.workspace_id=j.workspace_id AND v.asset_id=j.dataset_asset_id AND v.id=j.dataset_version_id
LEFT JOIN training_worker w ON w.workspace_id=j.workspace_id AND w.id=j.worker_id
LEFT JOIN issue i ON i.workspace_id=j.workspace_id AND i.id=j.issue_id
LEFT JOIN workspace ws ON ws.id=i.workspace_id
WHERE j.workspace_id=sqlc.arg(workspace_id)
AND (sqlc.narg(project_id)::uuid IS NULL OR j.project_id=sqlc.narg(project_id))
AND (sqlc.narg(dataset_version_id)::uuid IS NULL OR j.dataset_version_id=sqlc.narg(dataset_version_id))
AND (sqlc.narg(chat_session_id)::uuid IS NULL OR j.chat_session_id=sqlc.narg(chat_session_id))
AND (sqlc.narg(issue_id)::uuid IS NULL OR j.issue_id=sqlc.narg(issue_id))
AND (sqlc.arg(status)::text='' OR j.status=sqlc.arg(status)
    OR (sqlc.arg(status)='active' AND j.status IN ('queued','claimed','preparing','running','uploading','cancelling')))
AND (sqlc.arg(device_type)::text='' OR COALESCE(j.recipe->'resources'->>'device_type','gpu')=sqlc.arg(device_type))
AND (sqlc.arg(created_by_type)::text='' OR j.created_by_type=sqlc.arg(created_by_type))
AND (sqlc.arg(search)::text='' OR strpos(lower(concat_ws(chr(10),
    j.title, a.name, v.label, j.dataset_version_id::text, j.recipe->>'model_spec',
    ws.issue_prefix || '-' || i.number::text, w.node_name)), lower(sqlc.arg(search)::text)) > 0)
AND (sqlc.narg(cursor)::uuid IS NULL OR (j.created_at,j.id) < (SELECT created_at,id FROM training_job WHERE workspace_id=sqlc.arg(workspace_id) AND id=sqlc.narg(cursor)))
ORDER BY j.created_at DESC,j.id DESC LIMIT sqlc.arg(page_limit);

-- name: TrainingJobSummary :one
SELECT count(*) FILTER (WHERE status='proposed') AS proposed,
       count(*) FILTER (WHERE status IN ('queued','claimed','preparing','running','uploading','cancelling')) AS active,
       count(*) FILTER (WHERE status='succeeded') AS succeeded,
       count(*) FILTER (WHERE status='failed') AS failed
FROM training_job WHERE workspace_id=sqlc.arg(workspace_id);

-- name: LockTrainingQueue :many
SELECT * FROM training_job WHERE workspace_id=$1 AND status='queued'
ORDER BY priority DESC,created_at,id FOR UPDATE SKIP LOCKED;

-- name: ListWorkerActiveTrainingJobs :many
SELECT * FROM training_job WHERE workspace_id=$1 AND worker_id=$2 AND status IN ('claimed','preparing','running','uploading','cancelling');

-- name: LatestTrainingWorkerError :one
SELECT (error_code || CASE WHEN error_message = '' THEN '' ELSE ': ' || error_message END)::text AS recent_error
FROM training_job
WHERE workspace_id = sqlc.arg(workspace_id) AND worker_id = sqlc.arg(worker_id)
  AND status = 'failed' AND (error_code <> '' OR error_message <> '')
ORDER BY finished_at DESC NULLS LAST, updated_at DESC, id DESC
LIMIT 1;

-- name: LockWorkerActiveTrainingJobs :many
SELECT * FROM training_job WHERE workspace_id=$1 AND worker_id=$2
AND status IN ('claimed','preparing','running','uploading','cancelling')
ORDER BY id FOR UPDATE;

-- name: LockExpiredTrainingJobs :many
SELECT * FROM training_job WHERE status IN ('claimed','preparing','running','uploading','cancelling') AND lease_until <= now()
ORDER BY id FOR UPDATE SKIP LOCKED;

-- name: AuthenticateTrainingExecution :one
SELECT * FROM training_job WHERE id=$1
AND execution_token_expires_at>now() AND lease_until>now()
AND status IN ('claimed','preparing','running','uploading','cancelling');

-- name: ListTrainingReclaimWorkerIDsForWorkspace :many
SELECT worker_id FROM (
    SELECT j.worker_id FROM training_job j
    WHERE j.workspace_id=$1 AND j.worker_id IS NOT NULL
      AND j.status IN ('claimed','preparing','running','uploading','cancelling') AND j.lease_until<=now()
    UNION
    SELECT w.id AS worker_id FROM training_worker w
    WHERE w.workspace_id=$1 AND w.state IN ('active','pending')
      AND COALESCE(w.last_heartbeat_at,w.registered_at)<now()-interval '45 seconds'
) candidates
ORDER BY worker_id;

-- name: GetTrainingDatasetVersion :one
SELECT v.* FROM asset_version v JOIN asset a ON a.id=v.asset_id AND a.workspace_id=v.workspace_id
WHERE v.workspace_id=$1 AND v.id=$2 AND a.kind='dataset' AND a.archived_at IS NULL;

-- name: ListTrainingDatasetVersions :many
SELECT v.* FROM asset_version v JOIN asset a ON a.id=v.asset_id AND a.workspace_id=v.workspace_id
WHERE v.workspace_id=sqlc.arg(workspace_id) AND a.kind='dataset' AND a.archived_at IS NULL
AND (sqlc.narg(project_id)::uuid IS NULL OR a.project_id=sqlc.narg(project_id))
AND (sqlc.narg(cursor)::uuid IS NULL OR v.id>sqlc.narg(cursor))
ORDER BY v.id LIMIT sqlc.arg(page_limit);

-- name: ListTrainingDatasetFiles :many
SELECT * FROM asset_file WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 ORDER BY relative_path,id;

-- name: GetActiveTrainingDatasetFile :one
SELECT f.id, f.workspace_id, f.asset_id, f.version_id, f.relative_path, f.role,
       f.size_bytes, f.sha256, f.content_type,
       r.store_id, r.object_key
FROM asset_file f
JOIN asset_object_receipt r ON r.workspace_id=f.workspace_id AND r.asset_id=f.asset_id
 AND r.version_id=f.version_id AND r.file_id=f.id AND r.detached_at IS NULL AND r.deleted_at IS NULL
WHERE f.workspace_id=$1 AND f.asset_id=$2 AND f.version_id=$3 AND f.id=$4;
-- name: SaveTrainingJob :one
UPDATE training_job SET version = sqlc.arg(version),
    attempt_count = sqlc.arg(attempt_count),
    status = sqlc.arg(status),
    confirmed_by = sqlc.arg(confirmed_by),
    confirmed_at = sqlc.arg(confirmed_at),
    worker_id = sqlc.arg(worker_id),
    claim_token = sqlc.arg(claim_token),
    lease_until = sqlc.arg(lease_until),
    execution_token_hash = sqlc.arg(execution_token_hash),
    execution_token_expires_at = sqlc.arg(execution_token_expires_at),
    allocated_gpu_indices = sqlc.arg(allocated_gpu_indices),
    allocated_gpu_uuids = sqlc.arg(allocated_gpu_uuids),
    progress_current = sqlc.arg(progress_current),
    progress_total = sqlc.arg(progress_total),
    progress_stage = sqlc.arg(progress_stage),
    current_epoch = sqlc.arg(current_epoch),
    total_epochs = sqlc.arg(total_epochs),
    recipe = sqlc.arg(recipe),
    recipe_digest = sqlc.arg(recipe_digest),
    last_metric_seq = sqlc.arg(last_metric_seq),
    last_log_seq = sqlc.arg(last_log_seq),
    result = sqlc.arg(result),
    error_code = sqlc.arg(error_code),
    error_message = sqlc.arg(error_message),
    cancel_reason = sqlc.arg(cancel_reason),
    cancel_requested_at = sqlc.arg(cancel_requested_at),
    started_at = sqlc.arg(started_at),
    finished_at = sqlc.arg(finished_at),
    output_asset_id = sqlc.arg(output_asset_id),
    output_version_id = sqlc.arg(output_version_id), updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) RETURNING *;

-- name: LockExpiredTrainingJobsForWorkspace :many
SELECT * FROM training_job
WHERE workspace_id=$1 AND status IN ('claimed','preparing','running','uploading','cancelling') AND lease_until <= now()
ORDER BY id FOR UPDATE SKIP LOCKED;
