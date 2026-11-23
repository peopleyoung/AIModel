-- name: CreatePreannotationWorkflow :one
INSERT INTO preannotation_workflow (
 id, workspace_id, issue_id, source_issue_id, agent_id, accountable_user_id, connection_name,
 cvat_task_id, source_manifest_sha256, label_spec, model_config_sha256, expected_items, cvat_baseline, model_config, instructions
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING *;

-- name: CreatePreannotationItem :exec
INSERT INTO preannotation_item (workflow_id,attachment_id,filename,sha256,frame_index,width,height)
VALUES ($1,$2,$3,$4,$5,$6,$7);

-- name: CreatePreannotationUnit :exec
INSERT INTO preannotation_unit (id,workspace_id,workflow_id,attachment_id,ordinal,region)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: GetPreannotationWorkflow :one
SELECT * FROM preannotation_workflow WHERE workspace_id=$1 AND id=$2;

-- name: LockPreannotationWorkflow :one
SELECT * FROM preannotation_workflow WHERE workspace_id=$1 AND id=$2 FOR UPDATE;

-- name: ListIssuePreannotationWorkflows :many
SELECT * FROM preannotation_workflow WHERE workspace_id=$1 AND issue_id=$2 ORDER BY created_at DESC LIMIT 100;

-- name: ListDuePreannotationWorkflows :many
SELECT * FROM preannotation_workflow WHERE enabled AND status IN ('annotating','validating','importing','verifying')
AND (next_attempt_at IS NULL OR next_attempt_at<=now())
AND (lease_expires_at IS NULL OR lease_expires_at<now())
ORDER BY updated_at LIMIT 50;

-- name: LeasePreannotationWorkflow :one
UPDATE preannotation_workflow SET lease_token=$3,lease_expires_at=now()+interval '2 minutes'
WHERE workspace_id=$1 AND id=$2 AND enabled
AND status IN ('annotating','validating','importing','verifying')
AND (next_attempt_at IS NULL OR next_attempt_at<=now())
AND (lease_expires_at IS NULL OR lease_expires_at<now()) RETURNING *;

-- name: ReleasePreannotationWorkflow :exec
UPDATE preannotation_workflow SET lease_token=NULL,lease_expires_at=NULL
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3;

-- name: ListPreannotationItems :many
SELECT * FROM preannotation_item WHERE workflow_id=$1 ORDER BY frame_index;

-- name: ListPreannotationUnits :many
SELECT * FROM preannotation_unit WHERE workflow_id=$1 ORDER BY attachment_id,ordinal;

-- name: GetPreannotationTaskUnit :one
SELECT u.* FROM preannotation_unit u JOIN preannotation_workflow w ON w.id=u.workflow_id
WHERE u.workspace_id=$1 AND u.task_id=$2 AND w.status='annotating' AND w.enabled;

-- name: SetPreannotationUnitTask :one
UPDATE preannotation_unit SET task_id=$3,status='processing',attempt_count=attempt_count+1,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND status IN ('unread','failed') AND attempt_count<3
AND (next_attempt_at IS NULL OR next_attempt_at<=now()) RETURNING *;

-- name: CommitPreannotationUnit :one
UPDATE preannotation_unit SET status=$4,result=$5,result_digest=$6,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND task_id=$3 AND status='processing' RETURNING *;

-- name: FailPreannotationUnit :exec
UPDATE preannotation_unit SET status='failed',error=$4,next_attempt_at=now()+make_interval(secs=>$5::double precision),updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND task_id=$3 AND status='processing';

-- name: SetPreannotationItemResult :exec
UPDATE preannotation_item SET status=$3,coverage=$4,annotations=$5,updated_at=now()
WHERE workflow_id=$1 AND attachment_id=$2;

-- name: UpdatePreannotationWorkflow :one
UPDATE preannotation_workflow SET status=$3,enabled=$4,last_error=$5,next_attempt_at=$6,
active_unit_id=$7,import_idempotency_key=$8,import_request_id=$9,import_receipt=$10,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND lease_token IS NOT DISTINCT FROM $11 RETURNING *;

-- name: SetPreannotationTaskContext :exec
UPDATE agent_task_queue SET context=$2,native_model_config=$3,max_attempts=1 WHERE id=$1 AND status='queued';

-- name: GetPreannotationUnit :one
SELECT * FROM preannotation_unit WHERE workspace_id=$1 AND id=$2;

-- name: GetPreannotationItem :one
SELECT i.* FROM preannotation_item i JOIN preannotation_workflow w ON w.id=i.workflow_id
WHERE w.workspace_id=$1 AND i.workflow_id=$2 AND i.attachment_id=$3;

-- name: GetPreannotationTaskUnitAnyState :one
SELECT u.* FROM preannotation_unit u WHERE u.workspace_id=$1 AND u.task_id=$2;

-- name: LockPreannotationUnit :one
SELECT * FROM preannotation_unit WHERE workspace_id=$1 AND id=$2 FOR UPDATE;

-- name: ListPreannotationWorkflowTaskStates :many
SELECT u.id,u.task_id,u.status,u.attempt_count,t.status AS task_status,t.failure_reason
FROM preannotation_unit u LEFT JOIN agent_task_queue t ON t.id=u.task_id WHERE u.workflow_id=$1 ORDER BY u.attachment_id,u.ordinal;

-- name: LockPreannotationTask :one
SELECT * FROM agent_task_queue WHERE id=$1 FOR UPDATE;

-- name: LockPreannotationSession :one
SELECT id FROM native_session WHERE id=$1 AND workspace_id=$2 FOR UPDATE;

-- name: ResetPreannotationUnitsForResume :exec
UPDATE preannotation_unit u SET status='failed',attempt_count=0,next_attempt_at=NULL,error=NULL
WHERE u.workspace_id=$1 AND u.workflow_id=$2 AND
 ((u.status='failed' AND u.attempt_count>=3) OR
  (u.status='processing' AND EXISTS(SELECT 1 FROM agent_task_queue t WHERE t.id=u.task_id AND t.status='cancelled')));

-- name: ResetPreannotationWorkflowAttempts :exec
UPDATE preannotation_workflow SET attempts=0 WHERE workspace_id=$1 AND id=$2;

-- name: RecordPreannotationRetry :exec
UPDATE preannotation_workflow SET attempts=attempts+1,
 enabled=attempts<5,status=CASE WHEN attempts>=5 THEN 'paused' ELSE status END,
 last_error='preannotation: temporary service failure; bounded retry scheduled',
 next_attempt_at=now()+interval '15 seconds' * power(2,least(attempts,5)),updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND enabled AND lease_token=$3;
