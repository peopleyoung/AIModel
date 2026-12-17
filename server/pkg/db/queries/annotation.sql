-- name: GetAnnotationSpecByVersion :one
SELECT * FROM annotation_spec WHERE workspace_id = $1 AND version_id = $2;

-- name: UpsertAnnotationSpec :one
INSERT INTO annotation_spec (
    id, workspace_id, project_id, asset_id, version_id,
    spec_version, instructions, geometry_types, labels, allow_empty,
    revision, created_by, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10,
    1, $11, now(), now()
)
ON CONFLICT (version_id) DO UPDATE SET
    spec_version = EXCLUDED.spec_version,
    instructions = EXCLUDED.instructions,
    geometry_types = EXCLUDED.geometry_types,
    labels = EXCLUDED.labels,
    allow_empty = EXCLUDED.allow_empty,
    revision = annotation_spec.revision + 1,
    updated_at = now()
WHERE annotation_spec.workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: CreateAnnotationTask :one
INSERT INTO annotation_task (
    id, workspace_id, project_id, chat_session_id, issue_id, asset_id, version_id, spec_id,
    title, annotator_id, reviewer_id, status, spec_snapshot, proposed_file_ids,
    total_items, completed_items, approved_items, revision, create_operation_id,
    created_by, created_by_type
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8,
    $9, $10, $11, $12, $13, $14,
    $15, 0, 0, 1, $16,
    $17, $18
) RETURNING *;

-- name: GetAnnotationTask :one
SELECT * FROM annotation_task WHERE workspace_id = $1 AND id = $2;

-- name: LockAnnotationTask :one
SELECT * FROM annotation_task WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: GetAnnotationTaskByOperation :one
SELECT * FROM annotation_task WHERE workspace_id = $1 AND create_operation_id = $2;

-- name: ListAnnotationTasks :many
SELECT t.*, a.name AS asset_name, v.label AS version_label
FROM annotation_task t
JOIN asset a ON a.id = t.asset_id AND a.workspace_id = t.workspace_id
JOIN asset_version v ON v.id = t.version_id AND v.workspace_id = t.workspace_id
WHERE t.workspace_id = $1
  AND (sqlc.narg(version_id)::uuid IS NULL OR t.version_id = sqlc.narg(version_id)::uuid)
  AND (sqlc.narg(project_id)::uuid IS NULL OR t.project_id = sqlc.narg(project_id)::uuid)
  AND (sqlc.narg(chat_session_id)::uuid IS NULL OR t.chat_session_id = sqlc.narg(chat_session_id)::uuid)
  AND (sqlc.narg(issue_id)::uuid IS NULL OR t.issue_id = sqlc.narg(issue_id)::uuid)
  AND (sqlc.narg(annotator_id)::uuid IS NULL OR t.annotator_id = sqlc.narg(annotator_id)::uuid)
  AND (sqlc.narg(reviewer_id)::uuid IS NULL OR t.reviewer_id = sqlc.narg(reviewer_id)::uuid)
  AND (sqlc.arg(status)::text = '' OR t.status = sqlc.arg(status)::text)
ORDER BY t.updated_at DESC, t.id DESC
LIMIT sqlc.arg(page_limit);

-- name: UpdateAnnotationTaskState :one
UPDATE annotation_task
SET status = $3,
    total_items = $4,
    completed_items = $5,
    approved_items = $6,
    output_version_id = COALESCE(sqlc.narg(output_version_id)::uuid, output_version_id),
    revision = revision + 1,
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND revision = $7
RETURNING *;

-- name: CreateAnnotationTaskItem :one
INSERT INTO annotation_task_item (
    id, workspace_id, task_id, version_id, asset_file_id,
    ordinal, relative_path, image_width, image_height,
    status, is_negative, marks, ai_draft, active_lock, revision
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9,
    'unannotated', false, '[]'::jsonb, '[]'::jsonb, true, 1
) RETURNING *;

-- name: ListAnnotationTaskItems :many
SELECT * FROM annotation_task_item
WHERE workspace_id = $1 AND task_id = $2
  AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)::text)
ORDER BY ordinal ASC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListAllAnnotationTaskItems :many
SELECT * FROM annotation_task_item
WHERE workspace_id = $1 AND task_id = $2
ORDER BY ordinal ASC;

-- name: GetAnnotationTaskItem :one
SELECT * FROM annotation_task_item WHERE workspace_id = $1 AND task_id = $2 AND id = $3;

-- name: LockAnnotationTaskItem :one
SELECT * FROM annotation_task_item WHERE workspace_id = $1 AND task_id = $2 AND id = $3 FOR UPDATE;

-- name: UpdateAnnotationTaskItemMarks :one
UPDATE annotation_task_item
SET status = $4,
    is_negative = $5,
    marks = $6,
    review_note = CASE WHEN $4 = 'draft' THEN review_note ELSE '' END,
    revision = revision + 1,
    updated_by = $7,
    updated_at = now()
WHERE workspace_id = $1 AND task_id = $2 AND id = $3 AND revision = $8
RETURNING *;

-- name: SaveAnnotationTaskItemAIDraft :one
UPDATE annotation_task_item
SET ai_draft = $4,
    ai_draft_meta = $5,
    updated_at = now()
WHERE workspace_id = $1 AND task_id = $2 AND id = $3
RETURNING *;

-- name: ReviewAnnotationTaskItem :one
UPDATE annotation_task_item
SET status = $4,
    review_note = $5,
    reviewed_by = $6,
    reviewed_at = now(),
    revision = revision + 1,
    updated_at = now()
WHERE workspace_id = $1 AND task_id = $2 AND id = $3
RETURNING *;

-- name: SubmitAllTaskItems :exec
UPDATE annotation_task_item
SET status = 'submitted',
    is_negative = CASE WHEN status = 'unannotated' AND jsonb_array_length(marks) = 0 THEN true ELSE is_negative END,
    updated_at = now()
WHERE workspace_id = $1 AND task_id = $2 AND status IN ('unannotated', 'draft', 'returned');

-- name: ReleaseTaskItemLocks :exec
UPDATE annotation_task_item
SET active_lock = false,
    updated_at = now()
WHERE workspace_id = $1 AND task_id = $2 AND active_lock = true;

-- name: ListLockedFileIDsForVersion :many
SELECT asset_file_id FROM annotation_task_item
WHERE workspace_id = $1 AND version_id = $2 AND active_lock = true;

-- name: CreateAnnotationReviewEvent :one
INSERT INTO annotation_review_event (
    id, workspace_id, task_id, item_id, actor_id, action, task_revision, note
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
) RETURNING *;

-- name: ListAnnotationReviewEvents :many
SELECT * FROM annotation_review_event
WHERE workspace_id = $1 AND task_id = $2
ORDER BY created_at ASC
LIMIT 500;
