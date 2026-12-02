-- name: CreateTrainingDatasetRevision :one
INSERT INTO training_dataset_revision (workspace_id,process_id,revision,operation_id,input_digest,document,changed_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;
-- name: LatestTrainingDatasetRevision :one
SELECT * FROM training_dataset_revision WHERE workspace_id=$1 AND process_id=$2 ORDER BY revision DESC LIMIT 1;
-- name: FindTrainingDatasetOperation :one
SELECT * FROM training_dataset_revision WHERE workspace_id=$1 AND operation_id=$2;
-- name: ListTrainingDatasetRevisions :many
SELECT * FROM training_dataset_revision WHERE workspace_id=$1 AND process_id=$2 AND revision<$3 ORDER BY revision DESC LIMIT 26;
-- name: DeleteWorkspaceTrainingDatasetRevisions :exec
DELETE FROM training_dataset_revision WHERE workspace_id=$1;
