-- name: ListOntologyRoleBindings :many
SELECT DISTINCT ON (squad_id, agent_id) * FROM ontology_role_binding
WHERE workspace_id=$1 ORDER BY squad_id, agent_id, revision DESC;

-- name: GetOntologyRoleBinding :one
SELECT * FROM ontology_role_binding
WHERE workspace_id=$1 AND squad_id=$2 AND agent_id=$3 ORDER BY revision DESC LIMIT 1;

-- name: GetOntologyRoleBindingOperation :one
SELECT * FROM ontology_role_binding WHERE workspace_id=$1 AND client_token=$2;

-- name: InsertOntologyRoleBinding :one
INSERT INTO ontology_role_binding (id, workspace_id, squad_id, agent_id, revision, client_token, input_digest, document, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING *;

-- name: OntologySquadRequiresBinding :one
SELECT EXISTS(SELECT 1 FROM ontology_role_binding WHERE workspace_id=$1 AND squad_id=$2);

-- name: OntologyBindingAgentInSquad :one
SELECT a.* FROM agent a JOIN squad s ON s.workspace_id=a.workspace_id
WHERE a.workspace_id=sqlc.arg(workspace_id) AND a.id=sqlc.arg(agent_id) AND s.id=sqlc.arg(squad_id)
AND a.archived_at IS NULL AND s.archived_at IS NULL
AND (s.leader_id=a.id OR EXISTS(SELECT 1 FROM squad_member sm WHERE sm.squad_id=s.id AND sm.member_type='agent' AND sm.member_id=a.id))
FOR SHARE OF a, s;

-- name: GetOntologyRunBinding :one
SELECT * FROM ontology_run_binding WHERE workspace_id=$1 AND task_id=$2 AND attempt=$3 AND dispatched_at=$4;

-- name: InsertOntologyRunBinding :exec
INSERT INTO ontology_run_binding (workspace_id, task_id, attempt, dispatched_at, document)
VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING;

-- name: DeleteWorkspaceOntologyRoleBindings :exec
DELETE FROM ontology_role_binding WHERE workspace_id=$1;

-- name: DeleteWorkspaceOntologyRunBindings :exec
DELETE FROM ontology_run_binding WHERE workspace_id=$1;

-- name: OntologyResumeContainsBinding :one
SELECT EXISTS (
    SELECT 1 FROM ontology_run_binding b JOIN agent_task_queue t ON t.id=b.task_id
    WHERE b.workspace_id=sqlc.arg(workspace_id) AND t.agent_id=sqlc.arg(agent_id)
      AND ((sqlc.arg(session_id)::text <> '' AND t.session_id=sqlc.arg(session_id))
        OR (sqlc.arg(work_dir)::text <> '' AND t.work_dir=sqlc.arg(work_dir)))
);

-- name: OntologyRoleBindingRevokedAfter :one
SELECT EXISTS (
  SELECT 1 FROM ontology_role_binding
  WHERE workspace_id=$1 AND squad_id=$2 AND agent_id=$3 AND revision > $4
    AND document->>'state'='revoked'
);
