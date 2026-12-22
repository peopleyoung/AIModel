-- name: CreateTrainingCancelProposal :one
INSERT INTO training_cancel_proposal (id, workspace_id, job_id, reason, proposed_by)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(job_id), sqlc.arg(reason), sqlc.arg(proposed_by))
RETURNING *;

-- name: LockTrainingCancelProposal :one
SELECT * FROM training_cancel_proposal WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: GetTrainingCancelProposalByID :one
SELECT * FROM training_cancel_proposal WHERE workspace_id = $1 AND id = $2;

-- name: PendingTrainingCancelProposal :one
SELECT * FROM training_cancel_proposal WHERE workspace_id=$1 AND job_id=$2 AND status='proposed' ORDER BY created_at,id LIMIT 1;
-- name: SaveTrainingCancelProposal :one
UPDATE training_cancel_proposal SET version = sqlc.arg(version),
    status = sqlc.arg(status),
    confirmed_by = sqlc.arg(confirmed_by),
    confirmed_at = sqlc.arg(confirmed_at),
    rejected_by = sqlc.arg(rejected_by),
    rejected_at = sqlc.arg(rejected_at), updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) RETURNING *;
