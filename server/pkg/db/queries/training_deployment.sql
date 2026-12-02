-- name: SaveTrainingDeployment :execrows
INSERT INTO training_deployment (workspace_id,process_id,id,operation_id,review_id,target_environment,target_service,
  initiated_by,request_digest,state,document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'dispatching',$10)
ON CONFLICT DO NOTHING;

-- name: GetTrainingDeployment :one
SELECT * FROM training_deployment WHERE workspace_id=$1 AND process_id=$2 AND id=$3;

-- name: FindTrainingDeploymentOperation :one
SELECT * FROM training_deployment WHERE workspace_id=$1 AND operation_id=$2;

-- name: ListTrainingDeployments :many
SELECT * FROM training_deployment WHERE workspace_id=$1 AND process_id=$2 ORDER BY created_at DESC,id DESC LIMIT 25;

-- name: UpdateTrainingDeployment :exec
UPDATE training_deployment SET state=$4,document=$5 WHERE workspace_id=$1 AND process_id=$2 AND id=$3;

-- name: DeleteWorkspaceTrainingDeployments :exec
DELETE FROM training_deployment WHERE workspace_id=$1;
