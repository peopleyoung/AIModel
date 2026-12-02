-- name: SaveTrainingRollbackProposal :exec
INSERT INTO training_rollback (workspace_id,process_id,deployment_id,pause_id,id,target_environment,target_service,state,document)
VALUES ($1,$2,$3,$4,$5,$6,$7,'proposed',$8);

-- name: GetTrainingRollback :one
SELECT * FROM training_rollback WHERE workspace_id=$1 AND process_id=$2 AND deployment_id=$3 AND id=$4;

-- name: GetActiveTrainingRollback :one
SELECT * FROM training_rollback WHERE workspace_id=$1 AND pause_id=$2
AND state IN ('dispatching','accepted','recovering','partial','unknown','failed','verified');

-- name: ListTrainingRollbacks :many
SELECT * FROM training_rollback WHERE workspace_id=$1 AND process_id=$2 AND deployment_id=$3 ORDER BY created_at DESC,id DESC LIMIT 25;

-- name: UpdateTrainingRollback :exec
UPDATE training_rollback SET operation_id=$5,state=$6,document=$7,verified_at=$8
WHERE workspace_id=$1 AND process_id=$2 AND deployment_id=$3 AND id=$4;

-- name: ResumeTrainingRelease :execrows
UPDATE training_release_pause SET resumed_by=$3,resume_operation_id=$4,resume_reason=$5,resumed_at=clock_timestamp()
WHERE workspace_id=$1 AND id=$2 AND resumed_at IS NULL;

-- name: DeleteWorkspaceTrainingRollbacks :exec
DELETE FROM training_rollback WHERE workspace_id=$1;
