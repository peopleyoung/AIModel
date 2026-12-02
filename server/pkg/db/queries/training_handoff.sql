-- name: CreateTrainingHandoff :one
INSERT INTO training_process_handoff (workspace_id,process_id,id,task_id,requested_by,recipient_user_id,operation_id,request_digest,document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING *;

-- name: GetTrainingHandoff :one
SELECT * FROM training_process_handoff WHERE workspace_id=$1 AND process_id=$2 AND id=$3;

-- name: GetTrainingHandoffOperation :one
SELECT * FROM training_process_handoff WHERE workspace_id=$1 AND operation_id=$2;

-- name: GetTrainingHandoffResolution :one
SELECT * FROM training_process_handoff WHERE workspace_id=$1 AND resolution_operation_id=$2;

-- name: GetTrainingTaskHandoff :one
SELECT * FROM training_process_handoff WHERE workspace_id=$1 AND task_id=$2 ORDER BY id DESC LIMIT 1;

-- name: ListTrainingHandoffs :many
SELECT * FROM training_process_handoff WHERE workspace_id=$1 AND process_id=$2
AND id < sqlc.arg(before_id)::uuid ORDER BY id DESC LIMIT 26;

-- name: ClaimTrainingHandoff :exec
UPDATE training_process_handoff SET state='claimed',resolved_at=clock_timestamp(),resolved_by=recipient_user_id,
claim_attempt=$3,claim_dispatched_at=$4 WHERE workspace_id=$1 AND id=$2 AND state='offered';

-- name: DecideTrainingHandoff :one
UPDATE training_process_handoff SET state=$3,resolved_at=clock_timestamp(),resolved_by=$4,resolution_operation_id=$5,resolution_reason=$6
WHERE workspace_id=$1 AND id=$2 AND state='offered' RETURNING *;

-- name: DeleteWorkspaceTrainingHandoffs :exec
DELETE FROM training_process_handoff WHERE workspace_id=$1;
