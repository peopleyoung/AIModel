-- name: CreateTrainingWorker :one
INSERT INTO training_worker (id, workspace_id, node_name, token_hash, token_prefix, labels, max_parallel_jobs)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(node_name), sqlc.arg(token_hash), sqlc.arg(token_prefix), sqlc.arg(labels), sqlc.arg(max_parallel_jobs))
RETURNING *;

-- name: GetTrainingWorker :one
SELECT * FROM training_worker WHERE workspace_id = $1 AND id = $2;

-- name: LockTrainingWorker :one
SELECT * FROM training_worker WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: ListTrainingWorkers :many
SELECT * FROM training_worker WHERE workspace_id = $1 ORDER BY node_name, id;

-- name: AuthenticateTrainingWorker :one
SELECT * FROM training_worker WHERE id = $1 AND token_hash = $2 AND token_generation = $3 AND state <> 'revoked';

-- name: MarkTrainingWorkersOffline :exec
UPDATE training_worker SET state='offline', updated_at=now()
WHERE state IN ('active','pending') AND COALESCE(last_heartbeat_at,registered_at) < now()-interval '45 seconds';
-- name: SaveTrainingWorker :one
UPDATE training_worker SET state = sqlc.arg(state),
    hostname = sqlc.arg(hostname),
    token_hash = sqlc.arg(token_hash),
    token_prefix = sqlc.arg(token_prefix),
    token_generation = sqlc.arg(token_generation),
    worker_version = sqlc.arg(worker_version),
    labels = sqlc.arg(labels),
    hardware = sqlc.arg(hardware),
    gpu_count = sqlc.arg(gpu_count),
    max_parallel_jobs = sqlc.arg(max_parallel_jobs),
    last_heartbeat_at = sqlc.arg(last_heartbeat_at),
    last_claim_at = sqlc.arg(last_claim_at),
    revoked_at = sqlc.arg(revoked_at), updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) RETURNING *;

-- name: ListTrainingWorkspacesNeedingReclaim :many
SELECT DISTINCT workspace_id FROM (
    SELECT workspace_id FROM training_worker
    WHERE state IN ('active','pending') AND COALESCE(last_heartbeat_at,registered_at) < now()-interval '45 seconds'
    UNION
    SELECT workspace_id FROM training_job
    WHERE status IN ('claimed','preparing','running','uploading','cancelling') AND lease_until <= now()
    UNION
    SELECT workspace_id FROM training_artifact_upload
    WHERE state IN ('initializing','uploading','sealing') AND expires_at <= now()
) AS due_workspaces
ORDER BY workspace_id;

-- name: MarkTrainingWorkersOfflineForWorkspace :exec
UPDATE training_worker SET state='offline', updated_at=now()
WHERE workspace_id=$1 AND state IN ('active','pending')
AND COALESCE(last_heartbeat_at,registered_at) < now()-interval '45 seconds';
