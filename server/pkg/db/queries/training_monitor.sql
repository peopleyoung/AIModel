-- name: GetTrainingMonitorPolicy :one
SELECT * FROM training_monitor_policy
WHERE workspace_id=$1 AND target_environment=$2 AND target_service=$3;

-- name: SetTrainingMonitorPolicy :one
INSERT INTO training_monitor_policy (workspace_id,target_environment,target_service,connector_version,target_policy_digest,revision,configured_by,rules)
VALUES ($1,$2,$3,$4,$5,1,$6,$7)
ON CONFLICT (workspace_id,target_environment,target_service) DO UPDATE SET
connector_version=EXCLUDED.connector_version,target_policy_digest=EXCLUDED.target_policy_digest,
revision=training_monitor_policy.revision+1,configured_by=EXCLUDED.configured_by,rules=EXCLUDED.rules,updated_at=clock_timestamp()
RETURNING *;

-- name: GetTrainingMonitorSignal :one
SELECT * FROM training_monitor_signal WHERE workspace_id=$1 AND deployment_id=$2 AND signal_id=$3;

-- name: GetLatestTrainingMonitorSignal :one
SELECT * FROM training_monitor_signal WHERE workspace_id=$1 AND deployment_id=$2 AND kind=$3
ORDER BY observed_at DESC, recorded_at DESC LIMIT 1;

-- name: SaveTrainingMonitorSignal :exec
INSERT INTO training_monitor_signal (workspace_id,deployment_id,signal_id,kind,observed_at,document)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: ListTrainingMonitorSignals :many
SELECT * FROM training_monitor_signal WHERE workspace_id=$1 AND deployment_id=$2
ORDER BY observed_at DESC, recorded_at DESC, signal_id LIMIT 25;

-- name: GetLastReadyTrainingTargetDeployment :one
SELECT d.* FROM training_deployment d WHERE d.workspace_id=$1 AND d.target_environment=$2 AND d.target_service=$3
AND d.state='ready' AND NOT EXISTS (
  SELECT 1 FROM training_rollback r WHERE r.workspace_id=d.workspace_id AND r.target_environment=d.target_environment
    AND r.target_service=d.target_service AND r.state='verified' AND r.verified_at >= d.created_at
) ORDER BY d.created_at DESC,d.id DESC LIMIT 1;

-- name: ListMonitoredTrainingTargets :many
SELECT * FROM training_monitor_policy ORDER BY workspace_id,target_environment,target_service;

-- name: DeleteWorkspaceTrainingMonitorSignals :exec
DELETE FROM training_monitor_signal WHERE workspace_id=$1;

-- name: DeleteWorkspaceTrainingMonitorPolicies :exec
DELETE FROM training_monitor_policy WHERE workspace_id=$1;
