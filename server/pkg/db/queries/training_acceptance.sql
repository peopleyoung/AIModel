-- name: SaveTrainingEvaluationEvidence :exec
INSERT INTO training_evaluation_evidence (workspace_id,run_id,id,request_digest,recorded_by,document)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: GetTrainingEvaluationEvidence :one
SELECT * FROM training_evaluation_evidence WHERE workspace_id=$1 AND id=$2;

-- name: ListTrainingEvaluationEvidence :many
SELECT * FROM training_evaluation_evidence WHERE workspace_id=$1 AND run_id=$2 ORDER BY created_at DESC,id DESC LIMIT 50;

-- name: DeleteWorkspaceTrainingEvaluationEvidence :exec
DELETE FROM training_evaluation_evidence WHERE workspace_id=$1;

-- name: GetTrainingInputApprovalByID :one
SELECT * FROM asset_training_approval WHERE workspace_id=$1 AND process_id=$2 AND id=$3;

-- name: GetTrainingDatasetRevisionByDigest :one
SELECT * FROM training_dataset_revision WHERE workspace_id=$1 AND process_id=$2
AND document->>'content_digest'=sqlc.arg(content_digest)::text ORDER BY revision DESC LIMIT 1;

-- name: GetTrainingObjectiveByDigest :one
SELECT * FROM training_process_revision WHERE workspace_id=$1 AND process_id=$2
AND document->>'content_digest'=sqlc.arg(content_digest)::text ORDER BY revision DESC LIMIT 1;

-- name: GetExecutorTrainingEvaluation :one
SELECT * FROM asset_evaluation WHERE workspace_id=$1 AND training_run_id=$2;

-- name: ListTrainingAcceptanceReviews :many
SELECT * FROM stage_review WHERE workspace_id=$1 AND subject_type='training_candidate' AND subject_id=$2
ORDER BY created_at DESC,id DESC LIMIT 25;

-- name: CreateTrainingAcceptanceReview :one
INSERT INTO stage_review (workspace_id,id,operation_id,checkpoint,subject_type,subject_id,action,content_digest,ontology_version,connector_versions,target_state,scope,policy_revision,requested_by,expires_at,document,created_at)
VALUES ($1,$2,$3,'G4','training_candidate',$4,'accept_model',$5,$6,$7,'model_accepted',$8,$9,$10,$11,$12,clock_timestamp()) RETURNING *;
