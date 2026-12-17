-- name: CreateAssetImportProposal :one
INSERT INTO asset_import_proposal (
    id, workspace_id, project_id, chat_session_id, issue_id,
    attachment_id, target_asset_id, suggested_name, suggested_version_label,
    source_summary, auto_publish, preview_summary, status, created_by, created_by_type
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9,
    $10, $11, $12, 'pending', $13, $14
) RETURNING *;

-- name: GetAssetImportProposal :one
SELECT * FROM asset_import_proposal WHERE workspace_id = $1 AND id = $2;

-- name: LockAssetImportProposal :one
SELECT * FROM asset_import_proposal WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: ListAssetImportProposals :many
SELECT * FROM asset_import_proposal
WHERE workspace_id = $1
  AND (sqlc.narg(chat_session_id)::uuid IS NULL OR chat_session_id = sqlc.narg(chat_session_id)::uuid)
  AND (sqlc.narg(issue_id)::uuid IS NULL OR issue_id = sqlc.narg(issue_id)::uuid)
  AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)::text)
ORDER BY created_at DESC
LIMIT sqlc.arg(page_limit);

-- name: ConfirmAssetImportProposal :one
UPDATE asset_import_proposal
SET status = 'confirmed',
    result_asset_id = $3,
    result_version_id = $4,
    confirmed_by = $5,
    confirmed_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'pending'
RETURNING *;

-- name: DismissAssetImportProposal :one
UPDATE asset_import_proposal
SET status = 'dismissed',
    confirmed_by = $3,
    confirmed_at = now(),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'pending'
RETURNING *;
