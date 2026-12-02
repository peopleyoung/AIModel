-- name: CreateTrainingPlanRevision :one
INSERT INTO training_plan_revision (workspace_id,process_id,revision,operation_id,request_digest,document,changed_by)
VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;

-- name: ListTrainingPlanRevisions :many
SELECT * FROM training_plan_revision WHERE workspace_id=$1 AND process_id=$2 ORDER BY revision DESC LIMIT 25;

-- name: FindTrainingPlanOperation :one
SELECT * FROM training_plan_revision WHERE workspace_id=$1 AND operation_id=$2;

-- name: DeleteWorkspaceTrainingPlanRevisions :exec
DELETE FROM training_plan_revision WHERE workspace_id=$1;
