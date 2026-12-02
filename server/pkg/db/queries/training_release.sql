-- name: LatestTrainingReleaseRevision :one
SELECT * FROM training_release_revision WHERE workspace_id=$1 AND process_id=$2 ORDER BY revision DESC LIMIT 1;

-- name: GetTrainingReleaseRevision :one
SELECT * FROM training_release_revision WHERE workspace_id=$1 AND process_id=$2 AND revision=$3;

-- name: FindTrainingReleaseRevisionOperation :one
SELECT * FROM training_release_revision WHERE workspace_id=$1 AND operation_id=$2;

-- name: SaveTrainingReleaseRevision :exec
INSERT INTO training_release_revision (workspace_id,process_id,revision,id,operation_id,input_digest,changed_by,document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8);

-- name: ListTrainingReleaseReviews :many
SELECT * FROM stage_review WHERE workspace_id=$1 AND subject_type='training_release' AND subject_id=$2
ORDER BY created_at DESC,id DESC LIMIT 25;

-- name: CreateTrainingReleaseReview :one
INSERT INTO stage_review (workspace_id,id,operation_id,checkpoint,subject_type,subject_id,action,content_digest,
  ontology_version,connector_versions,target_state,scope,policy_revision,requested_by,expires_at,document,created_at)
VALUES ($1,$2,$3,'G5','training_release',$4,'deploy_model',$5,$6,$7,'deployment_authorized',$8,$9,$10,$11,$12,clock_timestamp())
RETURNING *;

-- name: DeleteWorkspaceTrainingReleaseRevisions :exec
DELETE FROM training_release_revision WHERE workspace_id=$1;
