-- name: GetAgentOntologyConfig :one
SELECT * FROM nuwa_agent_config WHERE workspace_id = $1 AND agent_id = $2;

-- name: LockAgentOntologyRevision :one
SELECT revision FROM nuwa_agent_config WHERE workspace_id = $1 AND agent_id = $2 FOR SHARE;

-- name: GetEnabledOntologyMcpServer :one
SELECT server.config
FROM workspace_mcp_server server
JOIN agent_mcp_server assignment ON assignment.server_id = server.id
WHERE server.workspace_id = $1 AND assignment.agent_id = $2 AND server.id = $3 AND assignment.enabled
FOR SHARE OF server, assignment;

-- name: PutAgentOntologyConfig :one
INSERT INTO nuwa_agent_config (workspace_id, agent_id, extraction_enabled, binding, revision)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (agent_id) DO UPDATE SET extraction_enabled = EXCLUDED.extraction_enabled,
binding = EXCLUDED.binding, revision = EXCLUDED.revision
WHERE nuwa_agent_config.workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: CreateOntologyExtraction :one
INSERT INTO nuwa_extraction (id, workspace_id, chat_session_id, project_id, creator_id, domain,
engine_version, embedding_config, materials)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING *;

-- name: GetLatestOntologyExtraction :one
SELECT * FROM nuwa_extraction WHERE workspace_id = $1 AND chat_session_id = $2
ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: LockLatestOntologyExtraction :one
SELECT * FROM nuwa_extraction WHERE workspace_id = $1 AND chat_session_id = $2
ORDER BY created_at DESC, id DESC LIMIT 1 FOR UPDATE;

-- name: GetPreviousOntologyExtraction :one
SELECT id FROM nuwa_extraction
WHERE workspace_id = $1 AND chat_session_id = $2 AND domain = $3
  AND (created_at < sqlc.arg(created_at)::timestamptz OR
       (created_at = sqlc.arg(created_at)::timestamptz AND id < sqlc.arg(id)::uuid))
ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: UpdateOntologyExtraction :one
UPDATE nuwa_extraction SET
    stage = sqlc.arg(stage), revision = revision + 1, dimensions = sqlc.arg(dimensions),
    result = sqlc.arg(result), candidate = sqlc.narg(candidate)
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) AND published_at IS NULL
RETURNING *;

-- name: PublishOntologyExtraction :one
UPDATE nuwa_extraction SET
    stage = 'published', published_catalog = sqlc.arg(catalog), published_by = sqlc.arg(published_by),
    published_at = now(), revision = revision + 1
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) AND published_at IS NULL AND candidate IS NOT NULL
RETURNING *;

-- name: GetPublishedOntology :one
SELECT * FROM nuwa_extraction WHERE workspace_id = $1 AND id = $2 AND published_at IS NOT NULL;

-- name: ListPublishedOntologies :many
SELECT id, project_id, domain, published_at
FROM nuwa_extraction WHERE workspace_id = $1 AND project_id IS NOT DISTINCT FROM sqlc.narg(project_id) AND published_at IS NOT NULL
ORDER BY published_at DESC, id LIMIT 100;

-- name: PinTaskOntologyBinding :one
UPDATE agent_task_queue SET ontology_binding = COALESCE(ontology_binding, sqlc.arg(binding))
WHERE id = sqlc.arg(id) AND agent_id = sqlc.arg(agent_id)
RETURNING ontology_binding;

-- name: DeleteUnpublishedChatOntologies :many
DELETE FROM nuwa_extraction WHERE workspace_id = $1 AND chat_session_id = $2 AND published_at IS NULL
RETURNING id;

-- name: AppendOntologyDecision :exec
UPDATE nuwa_extraction SET decisions = decisions || sqlc.arg(decision)::jsonb
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id) AND published_at IS NULL;
