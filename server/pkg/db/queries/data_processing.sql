-- name: CreateDatasetProcessingJob :one
INSERT INTO dataset_processing_job (
    id, workspace_id, project_id, chat_session_id, issue_id,
    job_type, status, title, source_refs, params, preview_summary,
    target_asset_id, target_annotation_task_id,
    suggested_name, suggested_version_label,
    operation_id, created_by, created_by_type,
    confirmed_by, confirmed_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10, $11,
    $12, $13,
    $14, $15,
    $16, $17, $18,
    $19, $20
) RETURNING *;

-- name: GetDatasetProcessingJob :one
SELECT * FROM dataset_processing_job
WHERE workspace_id = $1 AND id = $2;

-- name: GetDatasetProcessingJobByOperation :one
SELECT * FROM dataset_processing_job
WHERE workspace_id = $1 AND operation_id = $2;

-- name: LockDatasetProcessingJob :one
SELECT * FROM dataset_processing_job
WHERE workspace_id = $1 AND id = $2
FOR UPDATE;

-- name: ListDatasetProcessingJobs :many
SELECT * FROM dataset_processing_job
WHERE workspace_id = $1
  AND (sqlc.narg(chat_session_id)::uuid IS NULL OR chat_session_id = sqlc.narg(chat_session_id)::uuid)
  AND (sqlc.narg(issue_id)::uuid IS NULL OR issue_id = sqlc.narg(issue_id)::uuid)
  AND (sqlc.narg(target_asset_id)::uuid IS NULL OR target_asset_id = sqlc.narg(target_asset_id)::uuid OR result_asset_id = sqlc.narg(target_asset_id)::uuid)
  AND (sqlc.narg(target_annotation_task_id)::uuid IS NULL OR target_annotation_task_id = sqlc.narg(target_annotation_task_id)::uuid)
  AND (sqlc.arg(job_type)::text = '' OR job_type = sqlc.arg(job_type)::text)
  AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)::text)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_limit);

-- name: ConfirmDatasetProcessingJob :one
UPDATE dataset_processing_job
SET status = 'queued',
    confirmed_by = $3,
    confirmed_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'proposed'
RETURNING *;

-- name: DismissDatasetProcessingJob :one
UPDATE dataset_processing_job
SET status = 'dismissed',
    confirmed_by = $3,
    confirmed_at = now(),
    finished_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'proposed'
RETURNING *;

-- name: CancelDatasetProcessingJob :one
UPDATE dataset_processing_job
SET status = 'cancelled',
    finished_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status IN ('proposed', 'queued', 'running')
RETURNING *;

-- name: ClaimNextDatasetProcessingJob :one
UPDATE dataset_processing_job
SET status = 'running',
    started_at = now(),
    updated_at = now()
WHERE id = (
    SELECT j.id FROM dataset_processing_job j
    WHERE j.status = 'queued'
    ORDER BY j.created_at ASC, j.id ASC
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: FailOrphanRunningDatasetProcessingJobs :exec
UPDATE dataset_processing_job
SET status = 'failed',
    error_message = 'worker restarted while job was running; please re-submit',
    finished_at = now(),
    updated_at = now()
WHERE status = 'running';

-- name: UpdateDatasetProcessingJobProgress :exec
UPDATE dataset_processing_job
SET progress_current = $3,
    progress_total = $4,
    progress_stage = $5,
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'running';

-- name: CompleteDatasetProcessingJob :one
UPDATE dataset_processing_job
SET status = 'succeeded',
    result_asset_id = $3,
    result_version_id = $4,
    progress_current = $5,
    progress_total = $6,
    progress_stage = 'completed',
    report = $7,
    error_message = '',
    finished_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'running'
RETURNING *;

-- name: FailDatasetProcessingJob :one
UPDATE dataset_processing_job
SET status = 'failed',
    error_message = $3,
    report = $4,
    finished_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'running'
RETURNING *;

-- name: ListAssetVersionFilesWithReceipts :many
SELECT
    f.id,
    f.workspace_id,
    f.asset_id,
    f.version_id,
    f.relative_path,
    f.role,
    f.size_bytes,
    f.sha256,
    f.content_type,
    f.verification_status,
    f.media_width,
    f.media_height,
    r.id AS receipt_id,
    r.store_id,
    r.object_key,
    r.size_bytes AS receipt_size_bytes,
    r.sha256 AS receipt_sha256
FROM asset_file f
LEFT JOIN asset_object_receipt r
  ON r.workspace_id = f.workspace_id
 AND r.asset_id = f.asset_id
 AND r.version_id = f.version_id
 AND r.file_id = f.id
 AND r.detached_at IS NULL
 AND r.deleted_at IS NULL
WHERE f.workspace_id = $1
  AND f.asset_id = $2
  AND f.version_id = $3
ORDER BY f.relative_path ASC;

-- name: MarkAssetVersionPublishedWithReview :one
UPDATE asset_version
SET publication_status = 'published',
    verification_status = 'verified',
    review_status = $5,
    manifest_digest = $4,
    verified_at = now(),
    published_at = now(),
    revision = revision + 1
WHERE workspace_id = $1 AND asset_id = $2 AND id = $3
RETURNING *;

-- name: ListPublishedVerifiedModelVersions :many
SELECT
    a.id AS asset_id,
    a.name AS asset_name,
    a.description AS asset_description,
    a.project_id AS asset_project_id,
    v.id AS version_id,
    v.label AS version_label,
    v.metadata AS version_metadata,
    v.review_status AS version_review_status,
    v.published_at AS version_published_at,
    v.created_at AS version_created_at
FROM asset a
JOIN asset_version v
  ON v.workspace_id = a.workspace_id
 AND v.asset_id = a.id
WHERE a.workspace_id = $1
  AND a.kind = 'model'
  AND a.archived_at IS NULL
  AND v.publication_status = 'published'
  AND v.verification_status = 'verified'
  AND v.review_status <> 'rejected'
  AND (sqlc.narg(asset_id)::uuid IS NULL OR a.id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(version_id)::uuid IS NULL OR v.id = sqlc.narg(version_id)::uuid)
ORDER BY v.published_at DESC NULLS LAST, v.created_at DESC, v.id DESC
LIMIT 200;

-- name: ListWorkspaceAssetEvaluationsForModels :many
SELECT *
FROM asset_evaluation
WHERE workspace_id = $1
  AND model_version_id = ANY(sqlc.arg(model_version_ids)::uuid[])
ORDER BY created_at DESC, id DESC;
