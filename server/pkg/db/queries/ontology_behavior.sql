-- name: GetOntologyBehaviorOperation :one
SELECT * FROM ontology_behavior_operation WHERE workspace_id=$1 AND task_id=$2 AND attempt=$3 AND dispatched_at=$4 AND operation_id=$5;

-- name: InsertOntologyBehaviorOperation :exec
INSERT INTO ontology_behavior_operation (workspace_id,task_id,attempt,dispatched_at,operation_id,request_digest,document)
VALUES ($1,$2,$3,$4,$5,$6,$7);

-- name: DeleteWorkspaceOntologyBehaviorOperations :exec
DELETE FROM ontology_behavior_operation WHERE workspace_id=$1;

-- name: OntologyTaskHasRunBinding :one
SELECT EXISTS(SELECT 1 FROM ontology_run_binding WHERE workspace_id=$1 AND task_id=$2);

-- name: LockOntologyBehaviorTask :one
SELECT * FROM agent_task_queue WHERE id=$1 FOR UPDATE;
