-- name: ListWorkspaceModelChannels :many
SELECT * FROM workspace_model_channel WHERE workspace_id = $1 ORDER BY created_at, id;

-- name: GetWorkspaceModelChannel :one
SELECT * FROM workspace_model_channel WHERE workspace_id = $1 AND id = $2;

-- name: PutWorkspaceModelChannel :one
INSERT INTO workspace_model_channel (id, workspace_id, name, base_url, api_key_encrypted)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name,
    base_url = EXCLUDED.base_url,
    api_key_encrypted = EXCLUDED.api_key_encrypted,
    updated_at = now()
WHERE workspace_model_channel.workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: WorkspaceModelChannelHasModels :one
SELECT EXISTS (SELECT 1 FROM workspace_model WHERE workspace_id = $1 AND channel_id = $2);

-- name: DeleteWorkspaceModelChannel :execrows
DELETE FROM workspace_model_channel WHERE workspace_id = $1 AND id = $2;

-- name: ListWorkspaceModels :many
SELECT
    m.id,
    m.workspace_id,
    m.channel_id,
    m.name,
    m.upstream_model,
    m.capabilities,
    m.is_default,
    m.enabled,
    m.purpose,
    m.created_at,
    m.updated_at,
    c.name AS channel_name,
    c.base_url,
    c.api_key_encrypted
FROM workspace_model m
JOIN workspace_model_channel c ON c.id = m.channel_id AND c.workspace_id = m.workspace_id
WHERE m.workspace_id = $1
ORDER BY m.is_default DESC, m.created_at, m.id;

-- name: ListWorkspaceChatModels :many
SELECT
    m.id,
    m.workspace_id,
    m.channel_id,
    m.name,
    m.upstream_model,
    m.capabilities,
    m.is_default,
    m.enabled,
    m.purpose,
    m.created_at,
    m.updated_at,
    c.name AS channel_name,
    c.base_url,
    c.api_key_encrypted
FROM workspace_model m
JOIN workspace_model_channel c ON c.id = m.channel_id AND c.workspace_id = m.workspace_id
WHERE m.workspace_id = $1 AND m.purpose = 'chat'
ORDER BY m.is_default DESC, m.created_at, m.id;

-- name: GetWorkspaceModel :one
SELECT
    m.id,
    m.workspace_id,
    m.channel_id,
    m.name,
    m.upstream_model,
    m.capabilities,
    m.is_default,
    m.enabled,
    m.purpose,
    m.created_at,
    m.updated_at,
    c.name AS channel_name,
    c.base_url,
    c.api_key_encrypted
FROM workspace_model m
JOIN workspace_model_channel c ON c.id = m.channel_id AND c.workspace_id = m.workspace_id
WHERE m.workspace_id = $1 AND m.id = $2;

-- name: GetDefaultWorkspaceModel :one
SELECT
    m.id,
    m.workspace_id,
    m.channel_id,
    m.name,
    m.upstream_model,
    m.capabilities,
    m.is_default,
    m.enabled,
    m.purpose,
    m.created_at,
    m.updated_at,
    c.name AS channel_name,
    c.base_url,
    c.api_key_encrypted
FROM workspace_model m
JOIN workspace_model_channel c ON c.id = m.channel_id AND c.workspace_id = m.workspace_id
WHERE m.workspace_id = $1 AND m.purpose = $2 AND m.is_default AND m.enabled;

-- name: WorkspaceModelPurposeExists :one
SELECT EXISTS (SELECT 1 FROM workspace_model WHERE workspace_id = $1 AND purpose = $2);

-- name: PutWorkspaceModel :one
INSERT INTO workspace_model (id, workspace_id, channel_id, name, upstream_model, capabilities, is_default, enabled, purpose)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (id) DO UPDATE SET
    channel_id = EXCLUDED.channel_id,
    name = EXCLUDED.name,
    upstream_model = EXCLUDED.upstream_model,
    capabilities = EXCLUDED.capabilities,
    is_default = EXCLUDED.is_default,
    enabled = EXCLUDED.enabled,
    updated_at = now()
WHERE workspace_model.workspace_id = EXCLUDED.workspace_id
  AND workspace_model.purpose = EXCLUDED.purpose
RETURNING *;

-- name: ClearDefaultWorkspaceModel :exec
UPDATE workspace_model SET is_default = false, updated_at = now() WHERE workspace_id = $1 AND purpose = $2 AND is_default;

-- name: DeleteWorkspaceModel :execrows
DELETE FROM workspace_model WHERE workspace_id = $1 AND id = $2;

-- name: WorkspaceModelAssigned :one
SELECT EXISTS (SELECT 1 FROM agent WHERE workspace_id = $1 AND model = $2);

-- name: PinTaskNativeModel :one
UPDATE agent_task_queue SET native_model_config = COALESCE(native_model_config, sqlc.arg(config)::jsonb)
WHERE id = sqlc.arg(id) AND agent_id = sqlc.arg(agent_id)
RETURNING native_model_config;
