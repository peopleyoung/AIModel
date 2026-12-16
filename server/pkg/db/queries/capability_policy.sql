-- name: GetAgentCapabilityPolicy :one
SELECT * FROM agent_capability_policy WHERE workspace_id = $1 AND agent_id = $2;

-- name: LockAgentCapabilityPolicyRevision :one
SELECT revision FROM agent_capability_policy WHERE workspace_id = $1 AND agent_id = $2 FOR SHARE;

-- name: PutAgentCapabilityPolicy :one
INSERT INTO agent_capability_policy (workspace_id, agent_id, policy_id, mode, project_id, config, revision, updated_by, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
ON CONFLICT (agent_id) DO UPDATE SET
  policy_id = EXCLUDED.policy_id,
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
