-- name: GetLatestTrainingFeedback :one
SELECT * FROM training_feedback_revision WHERE workspace_id=$1 AND process_id=$2 AND deployment_id=$3 AND feedback_id=$4
ORDER BY revision DESC LIMIT 1;

-- name: ListTrainingFeedback :many
SELECT * FROM (
  SELECT DISTINCT ON (feedback_id) * FROM training_feedback_revision
  WHERE workspace_id=$1 AND process_id=$2 AND deployment_id=$3 AND (access_scope='workspace' OR sqlc.arg(include_restricted)::boolean)
  ORDER BY feedback_id,revision DESC
) latest ORDER BY created_at DESC,feedback_id DESC LIMIT 25;

-- name: ListTrainingFeedbackHistory :many
SELECT * FROM training_feedback_revision WHERE workspace_id=$1 AND process_id=$2 AND deployment_id=$3 AND feedback_id=$4
AND (access_scope='workspace' OR sqlc.arg(include_restricted)::boolean) ORDER BY revision DESC LIMIT 25;

-- name: FindTrainingFeedbackOperation :one
SELECT * FROM training_feedback_revision WHERE workspace_id=$1 AND operation_id=$2;

-- name: SaveTrainingFeedbackRevision :one
INSERT INTO training_feedback_revision (workspace_id,process_id,deployment_id,feedback_id,revision,operation_id,actor_id,access_scope,
state,sample_sha256,candidate_version_id,input_digest,content_digest,document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING *;

-- name: TrainingFeedbackSampleHashes :many
SELECT DISTINCT sample_sha256 FROM training_feedback_revision
WHERE workspace_id=$1 AND sample_sha256 <> '' AND sample_sha256=ANY(sqlc.arg(hashes)::text[]);

-- name: DeleteWorkspaceTrainingFeedback :exec
DELETE FROM training_feedback_revision WHERE workspace_id=$1;

-- name: TrainingFeedbackUnreviewedHashes :many
SELECT DISTINCT f.sample_sha256 FROM training_feedback_revision f
WHERE f.workspace_id=$1 AND f.sample_sha256 <> '' AND f.sample_sha256=ANY(sqlc.arg(hashes)::text[])
AND (f.access_scope <> 'workspace' OR NOT EXISTS (
  SELECT 1 FROM training_feedback_revision r
  JOIN ontology_source_material m ON m.workspace_id=r.workspace_id AND m.id=(r.document->'material'->>'id')::uuid
  JOIN ontology_source_material_revision latest ON latest.workspace_id=m.workspace_id AND latest.material_id=m.id
    AND latest.revision=m.latest_revision AND latest.access_scope='workspace'
  WHERE r.workspace_id=f.workspace_id AND r.feedback_id=f.feedback_id
    AND r.candidate_version_id=sqlc.arg(candidate_version_id) AND r.state='reviewed'
));
