-- name: CreateAnnotationDataset :one
INSERT INTO annotation_dataset (workspace_id, project_id, asset_id, version_id, records)
VALUES ($1,$2,$3,$4,$5) RETURNING *;

-- name: GetAnnotationDataset :one
SELECT * FROM annotation_dataset WHERE workspace_id=$1 AND project_id=$2 AND version_id=$3;

-- name: LockAnnotationDataset :one
SELECT * FROM annotation_dataset WHERE workspace_id=$1 AND project_id=$2 AND version_id=$3 FOR UPDATE;

-- name: UpdateAnnotationDataset :exec
UPDATE annotation_dataset SET records=$4 WHERE workspace_id=$1 AND project_id=$2 AND version_id=$3;

-- name: ListAnnotationDatasets :many
SELECT d.version_id, d.asset_id, a.name, v.label
FROM annotation_dataset d JOIN asset a ON a.id=d.asset_id AND a.workspace_id=d.workspace_id
JOIN asset_version v ON v.id=d.version_id AND v.asset_id=a.id AND v.workspace_id=d.workspace_id
WHERE d.workspace_id=$1 AND d.project_id=$2 AND a.project_id=d.project_id AND a.archived_at IS NULL
ORDER BY a.name, v.label, d.version_id;
