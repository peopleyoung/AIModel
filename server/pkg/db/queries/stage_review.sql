-- name: LockStageReviewWorkspace :one
SELECT id FROM workspace WHERE id=$1 FOR UPDATE;

-- name: LockStageReviewMember :one
SELECT * FROM member WHERE workspace_id=$1 AND user_id=$2 FOR SHARE;

-- name: GetStageReviewPolicy :one
SELECT * FROM stage_review_policy WHERE workspace_id=$1 AND checkpoint=$2 ORDER BY revision DESC LIMIT 1;

-- name: CreateStageReviewPolicy :one
INSERT INTO stage_review_policy (workspace_id,checkpoint,revision,reviewer_ids,changed_by) VALUES ($1,$2,$3,$4,$5) RETURNING *;

-- name: CreateStageReview :one
INSERT INTO stage_review (workspace_id,id,operation_id,checkpoint,subject_type,subject_id,action,content_digest,ontology_version,connector_versions,target_state,scope,policy_revision,requested_by,expires_at,document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) RETURNING *;

-- name: GetStageReview :one
SELECT * FROM stage_review WHERE workspace_id=$1 AND id=$2;

-- name: FindStageReviewOperation :one
SELECT * FROM stage_review WHERE workspace_id=$1 AND operation_id=$2;

-- name: ListStageReviews :many
SELECT * FROM stage_review WHERE workspace_id=$1 AND subject_type=$2 AND subject_id=$3 AND (created_at,id) < (sqlc.arg(before_time)::timestamptz,sqlc.arg(before_id)::uuid) ORDER BY created_at DESC, id DESC LIMIT $4;

-- name: CreateStageReviewEvent :one
INSERT INTO stage_review_event (workspace_id,review_id,sequence,operation_id,actor_id,origin,state,reason) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;

-- name: ListStageReviewEvents :many
SELECT * FROM stage_review_event WHERE workspace_id=$1 AND review_id=$2 ORDER BY sequence;

-- name: FindStageReviewEventOperation :one
SELECT * FROM stage_review_event WHERE workspace_id=$1 AND operation_id=$2;

-- name: GetOntologyPublication :one
SELECT * FROM ontology_publication WHERE workspace_id=$1 AND extraction_id=$2 AND version=$3;

-- name: LatestOntologyPublication :one
SELECT * FROM ontology_publication WHERE workspace_id=$1 AND extraction_id=$2 ORDER BY version DESC LIMIT 1;

-- name: ListOntologyPublications :many
SELECT * FROM ontology_publication WHERE workspace_id=$1 AND extraction_id=$2 AND version<$3 ORDER BY version DESC LIMIT $4;

-- name: CreateOntologyPublication :one
INSERT INTO ontology_publication (workspace_id,extraction_id,version,review_id,candidate_digest,document,published_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;

-- name: LockOntologyPublicationSources :many
SELECT id FROM ontology_source_material WHERE workspace_id=$1 AND id=ANY(sqlc.arg(ids)::uuid[]) ORDER BY id FOR SHARE;

-- name: ListOntologyPublicationLibrary :many
SELECT DISTINCT ON (extraction_id) * FROM ontology_publication
WHERE workspace_id=$1 AND extraction_id < sqlc.arg(before_id)::uuid
ORDER BY extraction_id DESC, version DESC LIMIT $2;
