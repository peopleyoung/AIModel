-- name: CreateTrainingArtifactUpload :one
INSERT INTO training_artifact_upload (id, workspace_id, job_id, file_id, relative_path, role, store_id, object_key, expected_size, expected_sha256, part_size, part_count, expires_at)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(job_id), sqlc.arg(file_id), sqlc.arg(relative_path), sqlc.arg(role), sqlc.arg(store_id), sqlc.arg(object_key), sqlc.arg(expected_size), sqlc.arg(expected_sha256), sqlc.arg(part_size), sqlc.arg(part_count), sqlc.arg(expires_at))
RETURNING *;

-- name: LockTrainingArtifactUpload :one
SELECT * FROM training_artifact_upload WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: GetTrainingArtifactUpload :one
SELECT * FROM training_artifact_upload WHERE workspace_id = $1 AND id = $2;

-- name: ListTrainingArtifactUploads :many
SELECT * FROM training_artifact_upload WHERE workspace_id=$1 AND job_id=$2 ORDER BY relative_path;

-- name: ListTrainingArtifactParts :many
SELECT * FROM training_artifact_upload_part WHERE workspace_id=$1 AND upload_id=$2 ORDER BY part_number;

-- name: LockExpiredTrainingUploads :many
SELECT * FROM training_artifact_upload WHERE state IN ('initializing','uploading','sealing') AND expires_at<=now()
ORDER BY expires_at,id LIMIT 100 FOR UPDATE SKIP LOCKED;
-- name: SaveTrainingArtifactPart :one
INSERT INTO training_artifact_upload_part (id, workspace_id, upload_id, part_number, size_bytes, sha256, etag, state)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(upload_id), sqlc.arg(part_number), sqlc.arg(size_bytes), sqlc.arg(sha256), sqlc.arg(etag), sqlc.arg(state))
ON CONFLICT (upload_id,part_number) DO UPDATE SET etag=EXCLUDED.etag,state=EXCLUDED.state,updated_at=now()
RETURNING *;

-- name: SaveTrainingArtifactUpload :one
UPDATE training_artifact_upload SET state = sqlc.arg(state),
    backend_upload_id = sqlc.arg(backend_upload_id),
    completed_at = sqlc.arg(completed_at),
    cleaned_at = sqlc.arg(cleaned_at), updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) RETURNING *;

-- name: LockExpiredTrainingUploadsForWorkspace :many
SELECT * FROM training_artifact_upload
WHERE workspace_id=$1 AND state IN ('initializing','uploading','sealing') AND expires_at<=now()
ORDER BY expires_at,id LIMIT 100 FOR UPDATE SKIP LOCKED;
