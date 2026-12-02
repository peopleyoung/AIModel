-- name: CreateTrainingIteration :one
INSERT INTO training_iteration (workspace_id, process_id, id, requested_by, operation_id, request_digest, proposal_digest, document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;

-- name: GetTrainingIteration :one
SELECT * FROM training_iteration WHERE workspace_id=$1 AND process_id=$2 AND id=$3;

-- name: GetTrainingIterationOperation :one
SELECT * FROM training_iteration WHERE workspace_id=$1 AND operation_id=$2;

-- name: GetIncomingTrainingIteration :one
SELECT * FROM training_iteration WHERE workspace_id=$1 AND successor_id=$2;

-- name: GetConfirmedTrainingIteration :one
SELECT * FROM training_iteration WHERE workspace_id=$1 AND process_id=$2 AND successor_id IS NOT NULL;

-- name: ListTrainingIterations :many
SELECT * FROM training_iteration WHERE workspace_id=$1 AND process_id=$2
AND id < sqlc.arg(before_id)::uuid ORDER BY id DESC LIMIT 26;

-- name: ConfirmTrainingIteration :one
UPDATE training_iteration SET successor_id=$4, confirmation_operation_id=$5, confirmed_by=$6, confirmed_at=clock_timestamp()
WHERE workspace_id=$1 AND process_id=$2 AND id=$3 AND successor_id IS NULL RETURNING *;

-- name: DeleteWorkspaceTrainingIterations :exec
DELETE FROM training_iteration WHERE workspace_id=$1;
