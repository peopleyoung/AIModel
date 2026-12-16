-- name: GetAsset :one
SELECT * FROM asset WHERE workspace_id=$1 AND id=$2;

-- name: LockAsset :one
SELECT * FROM asset WHERE workspace_id=$1 AND id=$2 FOR UPDATE;

-- name: CreateAsset :one
INSERT INTO asset (id,workspace_id,kind,name,description,project_id,owner_id,tags)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;

-- name: TouchAsset :exec
UPDATE asset SET updated_at=clock_timestamp() WHERE workspace_id=$1 AND id=$2;

-- name: ArchiveAsset :one
UPDATE asset SET archived_at=COALESCE(archived_at,now()),updated_at=clock_timestamp() WHERE workspace_id=$1 AND id=$2 RETURNING *;

-- name: CreateAssetVersion :one
INSERT INTO asset_version (id,workspace_id,asset_id,label,metadata,source_summary,created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;

-- name: GetAssetVersion :one
SELECT * FROM asset_version WHERE workspace_id=$1 AND asset_id=$2 AND id=$3;

-- name: ListAssetVersions :many
SELECT * FROM asset_version WHERE workspace_id=$1 AND asset_id=$2
AND (sqlc.narg(before_id)::uuid IS NULL OR (created_at,id) < (sqlc.narg(before_time)::timestamptz,sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC,id DESC LIMIT sqlc.arg(page_limit);

-- name: UpdateAssetDraft :one
UPDATE asset_version SET label=$4,metadata=$5,source_summary=$6,revision=revision+1,
 manifest_digest=NULL,verified_at=NULL,verification_status='pending'
WHERE workspace_id=$1 AND asset_id=$2 AND id=$3 AND revision=$7 AND publication_status='draft' RETURNING *;

-- name: PublishAssetVersion :one
UPDATE asset_version SET publication_status='published',published_at=now(),revision=revision+1
WHERE workspace_id=$1 AND asset_id=$2 AND id=$3 AND revision=$4 AND publication_status='draft' RETURNING *;

-- name: CreateAssetFile :exec
INSERT INTO asset_file (id,workspace_id,asset_id,version_id,relative_path,role,size_bytes,sha256,content_type)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9);

-- name: ListAssetFiles :many
SELECT * FROM asset_file WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3
AND (sqlc.narg(before_path)::text IS NULL OR relative_path > sqlc.narg(before_path)::text)
ORDER BY relative_path LIMIT sqlc.arg(page_limit);

-- name: DeleteAssetDraftFilesExcept :exec
DELETE FROM asset_file WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3
AND NOT (id=ANY(sqlc.arg(keep_ids)::uuid[]));

-- name: CreateAssetLocation :exec
INSERT INTO asset_location (id,workspace_id,asset_id,version_id,kind,reference_id,node,path,description)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9);

-- name: ListAssetLocations :many
SELECT l.*, (l.reference_id IS NULL OR EXISTS (
 SELECT 1 FROM issue i WHERE l.kind='issue' AND i.id=l.reference_id AND i.workspace_id=l.workspace_id
 UNION ALL SELECT 1 FROM annotation_task t WHERE l.kind='preannotation' AND t.id=l.reference_id AND t.workspace_id=l.workspace_id
 UNION ALL SELECT 1 FROM project_resource r WHERE l.kind='project_resource' AND r.id=l.reference_id AND r.workspace_id=l.workspace_id
))::boolean AS source_reference_exists
FROM asset_location l WHERE l.workspace_id=$1 AND l.asset_id=$2 AND l.version_id=$3 ORDER BY l.id;

-- name: DeleteAssetDraftLocations :exec
DELETE FROM asset_location WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3;

-- name: CreateAssetRelation :exec
INSERT INTO asset_relation (id,workspace_id,asset_id,version_id,source_version_id,kind) VALUES ($1,$2,$3,$4,$5,$6);

-- name: DeleteAssetDraftRelations :exec
DELETE FROM asset_relation WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3;

-- name: ListAssetRelations :many
SELECT r.*, source.asset_id AS source_asset_id, source.label AS source_label, source_asset.name AS source_name FROM asset_relation r
JOIN asset_version source ON source.id=r.source_version_id AND source.workspace_id=r.workspace_id
JOIN asset source_asset ON source_asset.id=source.asset_id AND source_asset.workspace_id=r.workspace_id
WHERE r.workspace_id=$1 AND r.asset_id=$2
AND (sqlc.narg(before_id)::uuid IS NULL OR r.id > sqlc.narg(before_id)::uuid)
ORDER BY r.id LIMIT sqlc.arg(page_limit);

-- name: CreateAssetAudit :exec
INSERT INTO asset_audit (id,workspace_id,asset_id,version_id,actor_id,action,revision) VALUES ($1,$2,$3,$4,$5,$6,$7);

-- name: ListAssetAudit :many
SELECT * FROM asset_audit WHERE workspace_id=$1 AND asset_id=$2
AND (sqlc.narg(before_id)::uuid IS NULL OR (created_at,id) < (sqlc.narg(before_time)::timestamptz,sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC,id DESC LIMIT sqlc.arg(page_limit);

-- name: ListAssets :many
SELECT sqlc.embed(a),sqlc.embed(v) FROM asset a
JOIN LATERAL (
 SELECT av.id FROM asset_version av WHERE av.workspace_id=a.workspace_id AND av.asset_id=a.id
 AND (sqlc.arg(publication)::text IN ('all','archived') OR av.publication_status=sqlc.arg(publication)::text)
 AND (sqlc.arg(format)::text='' OR av.metadata->>'format'=sqlc.arg(format)::text)
 AND (sqlc.arg(framework)::text='' OR av.metadata->>'framework'=sqlc.arg(framework)::text)
 AND (sqlc.arg(task_type)::text='' OR av.metadata->>'task_type'=sqlc.arg(task_type)::text)
 AND (sqlc.arg(verification)::text='' OR av.verification_status=sqlc.arg(verification)::text)
 AND (sqlc.arg(review)::text='' OR av.review_status=sqlc.arg(review)::text)
 ORDER BY av.created_at DESC,av.id DESC LIMIT 1
) chosen ON true JOIN asset_version v ON v.id=chosen.id AND v.workspace_id=a.workspace_id
WHERE a.workspace_id=sqlc.arg(workspace_id)
AND ((sqlc.arg(publication)::text='archived' AND a.archived_at IS NOT NULL) OR (sqlc.arg(publication)::text<>'archived' AND a.archived_at IS NULL))
AND (sqlc.arg(kind)::text='' OR a.kind=sqlc.arg(kind)::text)
AND (sqlc.arg(search)::text='' OR strpos(lower(a.name || ' ' || a.description),lower(sqlc.arg(search)::text))>0)
AND (sqlc.narg(project_id)::uuid IS NULL OR a.project_id=sqlc.narg(project_id)::uuid)
AND (sqlc.arg(tag)::text='' OR sqlc.arg(tag)::text=ANY(a.tags))
AND (sqlc.narg(before_id)::uuid IS NULL OR
 (sqlc.arg(sort)::text='updated_desc' AND (a.updated_at,a.id)<(sqlc.narg(before_time)::timestamptz,sqlc.narg(before_id)::uuid)) OR
 (sqlc.arg(sort)::text='name_asc' AND (a.name,a.id)>(sqlc.arg(before_name)::text,sqlc.narg(before_id)::uuid)))
ORDER BY CASE WHEN sqlc.arg(sort)::text='name_asc' THEN a.name END ASC,
CASE WHEN sqlc.arg(sort)::text='updated_desc' THEN a.updated_at END DESC,
CASE WHEN sqlc.arg(sort)::text='name_asc' THEN a.id END ASC,
CASE WHEN sqlc.arg(sort)::text='updated_desc' THEN a.id END DESC
LIMIT sqlc.arg(page_limit);

-- name: ValidateAssetLocationReference :one
SELECT EXISTS (
 SELECT 1 FROM issue i WHERE i.workspace_id=sqlc.arg(workspace_id) AND i.id=sqlc.arg(reference_id) AND sqlc.arg(kind)::text='issue'
 UNION ALL SELECT 1 FROM annotation_task t WHERE t.workspace_id=sqlc.arg(workspace_id) AND t.id=sqlc.arg(reference_id) AND sqlc.arg(kind)::text='preannotation'
 UNION ALL SELECT 1 FROM project_resource r WHERE r.workspace_id=sqlc.arg(workspace_id) AND r.id=sqlc.arg(reference_id) AND sqlc.arg(kind)::text='project_resource'
) AS valid;

-- name: ValidateAssetSourceVersion :one
SELECT EXISTS (SELECT 1 FROM asset_version WHERE workspace_id=$1 AND id=$2 AND publication_status='published') AS valid;

-- name: ListAssetVersionRelations :many
SELECT r.*, source.asset_id AS source_asset_id, source.label AS source_label, source_asset.name AS source_name FROM asset_relation r
JOIN asset_version source ON source.id=r.source_version_id AND source.workspace_id=r.workspace_id
JOIN asset source_asset ON source_asset.id=source.asset_id AND source_asset.workspace_id=r.workspace_id
WHERE r.workspace_id=$1 AND r.asset_id=$2 AND r.version_id=$3 ORDER BY r.id LIMIT 20;

-- name: UpdateAssetFileDimensions :exec
UPDATE asset_file SET media_width=$5, media_height=$6
WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND id=$4;

-- name: ListAllAssetVersionImageFiles :many
SELECT * FROM asset_file
WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND content_type LIKE 'image/%'
ORDER BY relative_path ASC LIMIT 2000;

-- name: GetAssetVersionByID :one
SELECT * FROM asset_version WHERE workspace_id=$1 AND id=$2;

-- name: MarkAssetVersionPublishedApproved :one
UPDATE asset_version
SET publication_status='published',
    published_at=COALESCE(published_at, now()),
    verification_status='verified',
    verified_at=COALESCE(verified_at, now()),
    manifest_digest=$4,
    review_status='approved',
    revision=revision+1
WHERE workspace_id=$1 AND asset_id=$2 AND id=$3
RETURNING *;
