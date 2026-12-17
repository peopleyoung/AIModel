-- name: GetAgentCapabilityPolicy :one
SELECT * FROM agent_capability_policy WHERE workspace_id = $1 AND agent_id = $2;

-- name: LockAgentCapabilityPolicyRevision :one
SELECT revision FROM agent_capability_policy WHERE workspace_id = $1 AND agent_id = $2 FOR SHARE;

-- name: PutAgentCapabilityPolicy :one
INSERT INTO agent_capability_policy (workspace_id, agent_id, policy_id, policy_version_id, mode, project_id, config, revision, updated_by, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
ON CONFLICT (agent_id) DO UPDATE SET
  policy_id = EXCLUDED.policy_id,
  policy_version_id = EXCLUDED.policy_version_id,
  mode = EXCLUDED.mode,
  project_id = EXCLUDED.project_id,
  config = EXCLUDED.config,
  revision = EXCLUDED.revision,
  updated_by = EXCLUDED.updated_by,
  updated_at = now()
WHERE agent_capability_policy.workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: DeleteAgentCapabilityPolicy :exec
DELETE FROM agent_capability_policy WHERE workspace_id = $1 AND agent_id = $2;

-- name: ListAgentCapabilityPolicyVersions :many
SELECT *
FROM agent_capability_policy_version
WHERE workspace_id = $1 AND agent_id = $2
ORDER BY version_num DESC;

-- name: GetAgentCapabilityPolicyVersionByID :one
SELECT *
FROM agent_capability_policy_version
WHERE workspace_id = $1 AND agent_id = $2 AND id = $3;

-- name: NextAgentCapabilityPolicyVersionNum :one
SELECT (COALESCE(MAX(version_num), 0) + 1)::int AS next_version
FROM agent_capability_policy_version
WHERE workspace_id = $1 AND agent_id = $2;

-- name: CreateAgentCapabilityPolicyVersion :one
INSERT INTO agent_capability_policy_version (
    id, workspace_id, agent_id, version_num, schema_version,
    title, description, source_format, raw_source, compiled_policy,
    content_sha256, status, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'active', $12)
RETURNING *;

-- name: DeprecateAgentCapabilityPolicyVersion :one
UPDATE agent_capability_policy_version
SET status = 'deprecated'
WHERE workspace_id = $1 AND agent_id = $2 AND id = $3
RETURNING *;

-- name: DeleteAgentCapabilityPolicyVersions :exec
DELETE FROM agent_capability_policy_version WHERE workspace_id = $1 AND agent_id = $2;

-- name: PinTaskCapabilityPolicy :one
UPDATE agent_task_queue
SET capability_policy_snapshot = COALESCE(capability_policy_snapshot, sqlc.arg(snapshot))
WHERE id = sqlc.arg(id) AND agent_id = sqlc.arg(agent_id)
RETURNING capability_policy_snapshot;

-- name: GetTaskCapabilityPolicySnapshot :one
SELECT t.capability_policy_snapshot, t.agent_id, a.workspace_id, t.issue_id, t.chat_session_id
FROM agent_task_queue t
JOIN agent a ON a.id = t.agent_id
WHERE t.id = $1;

-- name: ListWorkspaceCapabilityPolicies :many
SELECT *
FROM workspace_capability_policy
WHERE workspace_id = $1
ORDER BY policy_id ASC, version_num DESC;

-- name: GetWorkspaceCapabilityPolicyByID :one
SELECT *
FROM workspace_capability_policy
WHERE workspace_id = $1 AND id = $2;

-- name: NextWorkspaceCapabilityPolicyVersion :one
SELECT (COALESCE(MAX(version_num), 0) + 1)::int AS next_version
FROM workspace_capability_policy
WHERE workspace_id = $1 AND policy_id = $2;

-- name: CreateWorkspaceCapabilityPolicy :one
INSERT INTO workspace_capability_policy (
    id, workspace_id, policy_id, version_num, schema_version,
    title, description, source_format, raw_source, compiled_policy,
    content_sha256, status, created_by
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'active', $12)
RETURNING *;

-- name: DeprecateWorkspaceCapabilityPolicy :one
UPDATE workspace_capability_policy
SET status = 'deprecated'
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: CountAgentsBoundToCapabilityPolicyVersion :one
SELECT count(*)::int
FROM agent_capability_policy
WHERE workspace_id = $1 AND policy_version_id = $2;

-- name: ListWorkspaceMcpToolPinsByServer :many
SELECT *
FROM workspace_mcp_tool_pin
WHERE workspace_id = $1 AND server_id = $2
ORDER BY tool_name ASC;

-- name: ListApprovedWorkspaceMcpToolPins :many
SELECT *
FROM workspace_mcp_tool_pin
WHERE workspace_id = $1 AND approved = true
ORDER BY server_id ASC, tool_name ASC;

-- name: UpsertWorkspaceMcpToolPin :one
INSERT INTO workspace_mcp_tool_pin (
    id, workspace_id, server_id, tool_name, description,
    input_schema, schema_digest, risk, approved, pinned_by, pinned_at, updated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now(), now())
ON CONFLICT (workspace_id, server_id, tool_name) DO UPDATE SET
    description = EXCLUDED.description,
    input_schema = EXCLUDED.input_schema,
    schema_digest = EXCLUDED.schema_digest,
    risk = EXCLUDED.risk,
    approved = EXCLUDED.approved,
    pinned_by = EXCLUDED.pinned_by,
    pinned_at = now(),
    updated_at = now()
RETURNING *;

-- name: DeleteWorkspaceMcpToolPinsByServer :exec
DELETE FROM workspace_mcp_tool_pin
WHERE workspace_id = $1 AND server_id = $2;

-- name: DeleteUnlistedWorkspaceMcpToolPins :exec
DELETE FROM workspace_mcp_tool_pin
WHERE workspace_id = $1
  AND server_id = $2
  AND NOT (tool_name = ANY(sqlc.arg(keep_tools)::text[]));

-- name: InsertCapabilityBrokerAudit :exec
INSERT INTO capability_broker_audit (
    id, workspace_id, task_id, agent_id, policy_id, policy_version_id,
    policy_digest, server_id, server_name, tool_name, schema_digest,
    arguments_sha256, arguments_preview, status, error_code, duration_ms
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11,
    $12, $13, $14, $15, $16
);

-- name: ListCapabilityBrokerAudit :many
SELECT *
FROM capability_broker_audit
WHERE workspace_id = sqlc.arg(workspace_id)
  AND (sqlc.narg(agent_id)::uuid IS NULL OR agent_id = sqlc.narg(agent_id))
  AND (sqlc.narg(task_id)::uuid IS NULL OR task_id = sqlc.narg(task_id))
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status))
  AND (sqlc.narg(server_name)::text IS NULL OR server_name = sqlc.narg(server_name))
  AND (sqlc.narg(tool_name)::text IS NULL OR tool_name = sqlc.narg(tool_name))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_limit);
