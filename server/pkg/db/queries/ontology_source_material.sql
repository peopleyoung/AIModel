-- name: CreateOntologySourceMaterial :one
INSERT INTO ontology_source_material (id, workspace_id, latest_revision, created_by)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), 0, sqlc.arg(created_by))
RETURNING *;

-- name: LockOntologySourceMaterial :one
SELECT * FROM ontology_source_material
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
FOR UPDATE;

-- name: SetOntologySourceMaterialLatestRevision :execrows
UPDATE ontology_source_material
SET latest_revision = sqlc.arg(revision)
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
  AND latest_revision = sqlc.arg(previous_revision);

-- name: CreateOntologySourceMaterialRevision :one
INSERT INTO ontology_source_material_revision (
    id, workspace_id, material_id, revision, name, material_type,
    original_source, source_version, code_nature, access_scope,
    content, sha256, created_by, project_resource_id, content_summary
) VALUES (
    sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(material_id), sqlc.arg(revision),
    sqlc.arg(name), sqlc.arg(material_type), sqlc.arg(original_source),
    sqlc.arg(source_version), sqlc.arg(code_nature), sqlc.arg(access_scope),
    sqlc.arg(content), sqlc.arg(sha256), sqlc.arg(created_by), sqlc.narg(project_resource_id), sqlc.arg(content_summary)
)
RETURNING *;

-- name: GetOntologySourceMaterial :one
SELECT material.*, latest.id AS revision_id, latest.revision,
       latest.name, latest.material_type, latest.original_source,
       latest.source_version, latest.code_nature, latest.access_scope,
       latest.sha256, latest.content_summary, latest.created_by AS revision_created_by,
       latest.created_at AS revision_created_at
FROM ontology_source_material material
JOIN ontology_source_material_revision latest
  ON latest.workspace_id = material.workspace_id
 AND latest.material_id = material.id
 AND latest.revision = material.latest_revision
WHERE material.workspace_id = sqlc.arg(workspace_id)
  AND material.id = sqlc.arg(id);

-- name: GetOntologySourceMaterialRevision :one
SELECT * FROM ontology_source_material_revision
WHERE workspace_id = sqlc.arg(workspace_id)
  AND material_id = sqlc.arg(material_id)
  AND revision = sqlc.arg(revision);

-- name: ListOntologySourceMaterials :many
SELECT material.*, latest.id AS revision_id, latest.revision,
       latest.name, latest.material_type, latest.original_source,
       latest.source_version, latest.code_nature, latest.access_scope,
       latest.sha256, latest.content_summary, latest.created_by AS revision_created_by,
       latest.created_at AS revision_created_at
FROM ontology_source_material material
JOIN ontology_source_material_revision latest
  ON latest.workspace_id = material.workspace_id
 AND latest.material_id = material.id
 AND latest.revision = material.latest_revision
WHERE material.workspace_id = sqlc.arg(workspace_id)
  AND (sqlc.arg(include_maintainers)::boolean OR latest.access_scope = 'workspace')
  AND (sqlc.narg(before_created_at)::timestamptz IS NULL
       OR (material.created_at, material.id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY material.created_at DESC, material.id DESC
LIMIT sqlc.arg(page_limit);
