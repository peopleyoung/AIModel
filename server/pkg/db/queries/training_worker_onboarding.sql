-- name: CreateTrainingWorkerOnboarding :one
INSERT INTO training_worker_onboarding (
    id, workspace_id, worker_id, created_by, mode, state, target_host,
    target_port, node_name, labels, max_parallel_jobs, host_data_dir,
    current_step, steps, bootstrap_code_hash, bootstrap_code_expires_at,
    bootstrap_code_used_at, detected_hardware, error_code, error_message,
    container_logs_tail, finished_at
) VALUES (
    sqlc.arg(id), sqlc.arg(workspace_id), sqlc.narg(worker_id), sqlc.arg(created_by),
    sqlc.arg(mode), sqlc.arg(state), sqlc.arg(target_host), sqlc.arg(target_port),
    sqlc.arg(node_name), sqlc.arg(labels), sqlc.arg(max_parallel_jobs),
    sqlc.arg(host_data_dir), sqlc.arg(current_step), sqlc.arg(steps),
    sqlc.narg(bootstrap_code_hash), sqlc.narg(bootstrap_code_expires_at),
    sqlc.narg(bootstrap_code_used_at), sqlc.arg(detected_hardware),
    sqlc.arg(error_code), sqlc.arg(error_message), sqlc.arg(container_logs_tail),
    sqlc.narg(finished_at)
) RETURNING *;

-- name: GetTrainingWorkerOnboarding :one
SELECT * FROM training_worker_onboarding
WHERE workspace_id = $1 AND id = $2;

-- name: GetTrainingWorkerOnboardingByCode :one
SELECT * FROM training_worker_onboarding
WHERE bootstrap_code_hash = sqlc.arg(bootstrap_code_hash)
  AND mode = 'command'
  AND bootstrap_code_used_at IS NULL
  AND bootstrap_code_expires_at > now();

-- name: LockTrainingWorkerOnboarding :one
SELECT * FROM training_worker_onboarding
WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: ListTrainingWorkerOnboardings :many
SELECT * FROM training_worker_onboarding
WHERE workspace_id = $1
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_limit);

-- name: ClaimNextPendingTrainingWorkerOnboardingRevocation :many
WITH candidates AS (
    SELECT workspace_id, id
    FROM training_worker_onboarding
    WHERE state = 'cancelled'
      AND error_message = 'token_revoke_pending'
      AND updated_at < now() - interval '60 seconds'
    ORDER BY updated_at, id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE training_worker_onboarding AS onboarding
SET updated_at = now()
FROM candidates
WHERE onboarding.workspace_id = candidates.workspace_id
  AND onboarding.id = candidates.id
RETURNING onboarding.*;

-- name: MarkTrainingWorkerOnboardingTokenRevokePending :execrows
UPDATE training_worker_onboarding
SET error_message = 'token_revoke_pending', updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
  AND state = 'cancelled'
  AND error_message IN ('', 'token_revoke_pending');

-- name: ClearTrainingWorkerOnboardingTokenRevokePending :execrows
UPDATE training_worker_onboarding
SET error_message = '', updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
  AND state = 'cancelled'
  AND error_message = 'token_revoke_pending';

-- name: SaveTrainingWorkerOnboarding :one
UPDATE training_worker_onboarding SET
    worker_id = sqlc.narg(worker_id),
    state = sqlc.arg(state),
    target_host = sqlc.arg(target_host),
    target_port = sqlc.arg(target_port),
    node_name = sqlc.arg(node_name),
    labels = sqlc.arg(labels),
    max_parallel_jobs = sqlc.arg(max_parallel_jobs),
    host_data_dir = sqlc.arg(host_data_dir),
    current_step = sqlc.arg(current_step),
    steps = sqlc.arg(steps),
    bootstrap_code_hash = sqlc.narg(bootstrap_code_hash),
    bootstrap_code_expires_at = sqlc.narg(bootstrap_code_expires_at),
    bootstrap_code_used_at = sqlc.narg(bootstrap_code_used_at),
    detected_hardware = sqlc.arg(detected_hardware),
    error_code = sqlc.arg(error_code),
    error_message = sqlc.arg(error_message),
    container_logs_tail = sqlc.arg(container_logs_tail),
    updated_at = now(),
    finished_at = sqlc.narg(finished_at)
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: SaveTrainingWorkerOnboardingActive :one
UPDATE training_worker_onboarding SET
    worker_id = sqlc.narg(worker_id),
    state = sqlc.arg(state),
    target_host = sqlc.arg(target_host),
    target_port = sqlc.arg(target_port),
    node_name = sqlc.arg(node_name),
    labels = sqlc.arg(labels),
    max_parallel_jobs = sqlc.arg(max_parallel_jobs),
    host_data_dir = sqlc.arg(host_data_dir),
    current_step = sqlc.arg(current_step),
    steps = sqlc.arg(steps),
    bootstrap_code_hash = sqlc.narg(bootstrap_code_hash),
    bootstrap_code_expires_at = sqlc.narg(bootstrap_code_expires_at),
    bootstrap_code_used_at = sqlc.narg(bootstrap_code_used_at),
    detected_hardware = sqlc.arg(detected_hardware),
    error_code = sqlc.arg(error_code),
    error_message = sqlc.arg(error_message),
    container_logs_tail = sqlc.arg(container_logs_tail),
    updated_at = now(),
    finished_at = sqlc.narg(finished_at)
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id)
  AND state IN ('pending', 'running')
RETURNING *;

-- name: ConsumeTrainingWorkerOnboardingCode :one
UPDATE training_worker_onboarding SET
    bootstrap_code_used_at = now(),
    state = 'running',
    current_step = 'register',
    updated_at = now()
WHERE bootstrap_code_hash = sqlc.arg(bootstrap_code_hash)
  AND mode = 'command'
  AND bootstrap_code_used_at IS NULL
  AND bootstrap_code_expires_at > now()
RETURNING *;

-- name: DeleteTrainingWorkerOnboarding :exec
DELETE FROM training_worker_onboarding WHERE workspace_id = $1 AND id = $2;

-- name: DeleteTrainingWorkerOnboardingsForWorkspace :exec
DELETE FROM training_worker_onboarding WHERE workspace_id = $1;
