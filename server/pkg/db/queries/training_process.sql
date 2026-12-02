-- name: CreateTrainingProcess :one
INSERT INTO training_process (id,workspace_id,squad_id,created_by,client_token,input_digest) VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;
-- name: GetTrainingProcess :one
SELECT * FROM training_process WHERE workspace_id=$1 AND id=$2;
-- name: FindTrainingProcessOperation :one
SELECT * FROM training_process WHERE workspace_id=$1 AND client_token=$2;
-- name: ListTrainingProcesses :many
SELECT * FROM training_process WHERE workspace_id=$1 AND id < sqlc.arg(before_id)::uuid ORDER BY id DESC LIMIT 26;
-- name: CreateTrainingProcessRevision :one
INSERT INTO training_process_revision (workspace_id,process_id,revision,operation_id,input_digest,document,changed_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;
-- name: LatestTrainingProcessRevision :one
SELECT * FROM training_process_revision WHERE workspace_id=$1 AND process_id=$2 ORDER BY revision DESC LIMIT 1;
-- name: ListTrainingProcessRevisions :many
SELECT * FROM training_process_revision WHERE workspace_id=$1 AND process_id=$2 AND revision<$3 ORDER BY revision DESC LIMIT 26;
-- name: FindTrainingProcessRevisionOperation :one
SELECT * FROM training_process_revision WHERE workspace_id=$1 AND operation_id=$2;
-- name: GetTrainingProcessRole :one
SELECT * FROM ontology_role_binding WHERE workspace_id=$1 AND id=$2;
-- name: LockTrainingProcessTask :one
SELECT t.* FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id WHERE a.workspace_id=$1 AND t.id=$2 FOR UPDATE OF t;
-- name: LinkTrainingProcessTask :one
INSERT INTO training_process_task (workspace_id,process_id,task_id,operation_id,linked_by,input_digest) VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;
-- name: GetTrainingProcessTask :one
SELECT * FROM training_process_task WHERE workspace_id=$1 AND task_id=$2;
-- name: FindTrainingProcessTaskOperation :one
SELECT * FROM training_process_task WHERE workspace_id=$1 AND operation_id=$2;
-- name: ListTrainingProcessTasks :many
SELECT DISTINCT ON (t.id) t.id,t.issue_id,t.agent_id,t.status,t.attempt,l.linked_by,l.created_at
FROM (SELECT task_id,NULL::uuid AS issue_id,linked_by,created_at FROM training_process_task pt WHERE pt.workspace_id=$1 AND pt.process_id=$2
 UNION ALL SELECT NULL::uuid AS task_id,issue_id,linked_by,created_at FROM training_process_issue pi WHERE pi.workspace_id=$1 AND pi.process_id=$2) l
JOIN agent_task_queue t ON t.id=l.task_id OR t.issue_id=l.issue_id
ORDER BY t.id,l.created_at;
-- name: DeleteWorkspaceTrainingProcessTasks :exec
DELETE FROM training_process_task WHERE workspace_id=$1;
-- name: DeleteWorkspaceTrainingProcessRevisions :exec
DELETE FROM training_process_revision WHERE workspace_id=$1;
-- name: DeleteWorkspaceTrainingProcesses :exec
DELETE FROM training_process WHERE workspace_id=$1;
-- name: GetTrainingProcessIssue :one
SELECT * FROM training_process_issue WHERE workspace_id=$1 AND issue_id=$2;
-- name: LinkTrainingProcessIssue :exec
INSERT INTO training_process_issue (workspace_id,issue_id,process_id,linked_by) VALUES ($1,$2,$3,$4);
-- name: TrainingIssueHasActiveRuns :one
SELECT EXISTS(SELECT 1 FROM agent_task_queue WHERE issue_id=$1 AND status IN ('dispatched','running','waiting_local_directory'));
-- name: DeleteWorkspaceTrainingProcessIssues :exec
DELETE FROM training_process_issue WHERE workspace_id=$1;
-- name: WaitTrainingProcessClaim :one
UPDATE agent_task_queue SET status='deferred',fire_at=now()+interval '5 seconds',
 dispatched_at=NULL,prepare_lease_expires_at=NULL,delivered_comment_ids='{}'
WHERE id=$1 AND runtime_id=$2 AND dispatched_at=$3 AND status='dispatched' AND started_at IS NULL RETURNING *;
