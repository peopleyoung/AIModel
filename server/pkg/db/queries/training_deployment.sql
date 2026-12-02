-- name: SaveTrainingDeployment :execrows
INSERT INTO training_deployment (workspace_id,process_id,id,operation_id,review_id,target_environment,target_service,
  initiated_by,request_digest,state,document,batch_index)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'dispatching',$10,$11)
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

-- name: GetLatestTrainingTargetDeployment :one
SELECT * FROM training_deployment WHERE workspace_id=$1 AND target_environment=$2 AND target_service=$3
AND state <> 'blocked' ORDER BY created_at DESC,id DESC LIMIT 1;

-- name: GetActiveTrainingReleasePause :one
SELECT * FROM training_release_pause WHERE workspace_id=$1 AND target_environment=$2 AND target_service=$3 AND resumed_at IS NULL;

-- name: GetTrainingReleasePause :one
SELECT * FROM training_release_pause WHERE workspace_id=$1 AND id=$2;

-- name: SaveTrainingReleasePause :one
INSERT INTO training_release_pause (workspace_id,id,deployment_id,target_environment,target_service,paused_by,source,reason)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;

-- name: DeleteWorkspaceTrainingReleasePauses :exec
DELETE FROM training_release_pause WHERE workspace_id=$1;
