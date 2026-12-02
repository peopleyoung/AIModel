-- name: GetTrainingVersionAsset :one
SELECT asset_id FROM asset_version WHERE workspace_id=$1 AND id=$2;

-- name: GetAssetTrainingApproval :one
SELECT * FROM asset_training_approval WHERE workspace_id=$1 AND version_id=$2 AND manifest_digest=$3 AND process_id IS NULL AND revoked_at IS NULL;

-- name: CreateAssetTrainingApproval :one
INSERT INTO asset_training_approval(id,workspace_id,version_id,manifest_digest,actor_id,rationale)
VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT (workspace_id,version_id,manifest_digest) WHERE process_id IS NULL AND revoked_at IS NULL
DO UPDATE SET rationale=asset_training_approval.rationale RETURNING *;

-- name: RevokeAssetTrainingApproval :exec
UPDATE asset_training_approval SET revoked_at=now()
WHERE workspace_id=$1 AND version_id=$2 AND manifest_digest=$3 AND process_id IS NULL AND revoked_at IS NULL;

-- name: GetScopedTrainingApproval :one
SELECT * FROM asset_training_approval WHERE workspace_id=$1 AND process_id=$2 AND scope_digest=$3
ORDER BY (revoked_at IS NULL) DESC, created_at DESC, id DESC LIMIT 1;

-- name: ListScopedTrainingApprovals :many
SELECT * FROM asset_training_approval WHERE workspace_id=$1 AND process_id=$2
ORDER BY created_at DESC,id DESC LIMIT 25;

-- name: GetScopedTrainingApprovalOperation :one
SELECT * FROM asset_training_approval WHERE workspace_id=$1 AND process_id=$2
AND (authorize_operation_id=$3 OR revoke_operation_id=$3);

-- name: CreateScopedTrainingApproval :one
INSERT INTO asset_training_approval (id,workspace_id,version_id,manifest_digest,actor_id,rationale,process_id,scope_digest,scope_document,authorize_operation_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING *;

-- name: RevokeScopedTrainingApproval :one
UPDATE asset_training_approval SET revoked_at=now(),revoked_by=$3,revocation_reason=$4,revoke_operation_id=$5
WHERE workspace_id=$1 AND id=$2 AND process_id IS NOT NULL AND revoked_at IS NULL RETURNING *;

-- name: CreateAssetTrainingRun :one
INSERT INTO asset_training_run(id,workspace_id,actor_id,client_token,runner_id,spec,spec_digest,inputs,output_asset_id,output_version_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING *;

-- name: GetAssetTrainingRunByToken :one
SELECT * FROM asset_training_run WHERE workspace_id=$1 AND actor_id=$2 AND client_token=$3;

-- name: GetAssetTrainingRun :one
SELECT * FROM asset_training_run WHERE workspace_id=$1 AND id=$2;

-- name: LockAssetTrainingRun :one
SELECT * FROM asset_training_run WHERE workspace_id=$1 AND id=$2 FOR UPDATE;

-- name: ListAssetTrainingRuns :many
SELECT * FROM asset_training_run r WHERE workspace_id=$1
AND (sqlc.narg(before_id)::uuid IS NULL OR id<sqlc.narg(before_id)::uuid)
AND (sqlc.narg(version_id)::uuid IS NULL OR output_version_id=sqlc.narg(version_id)::uuid
 OR EXISTS(SELECT 1 FROM jsonb_array_elements(r.inputs) i WHERE (i->>'version_id')::uuid=sqlc.narg(version_id)::uuid))
ORDER BY id DESC LIMIT sqlc.arg(page_limit);

-- name: ClaimAssetTrainingRun :one
UPDATE asset_training_run SET lease_token=sqlc.arg(lease_token),lease_until=now()+interval '2 minutes',updated_at=now()
WHERE asset_training_run.id=(SELECT c.id FROM asset_training_run c
WHERE c.runner_id=sqlc.arg(runner_id) AND c.state IN ('queued','preparing','running','collecting','cancelling')
AND c.poll_at<=now() AND (c.lease_until IS NULL OR c.lease_until<now())
ORDER BY c.poll_at,c.id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING *;

-- name: RenewAssetTrainingLease :one
UPDATE asset_training_run SET lease_until=now()+interval '2 minutes'
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3 AND state=$4 AND lease_until>now() RETURNING id;

-- name: SaveAssetTrainingProgress :one
UPDATE asset_training_run SET state=sqlc.arg(next_state),job_id=sqlc.arg(job_id),
 result=sqlc.narg(result),output_declaration=sqlc.narg(output_declaration),
 executor_state=sqlc.arg(executor_state),executor_observed_at=sqlc.narg(executor_observed_at),
 error_code=sqlc.arg(error_code),poll_at=now()+interval '10 seconds',
 finished_at=CASE WHEN sqlc.arg(next_state)::text IN ('succeeded','failed','cancelled') THEN now() ELSE NULL END,
 lease_token=NULL,lease_until=NULL,updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND id=sqlc.arg(id) AND lease_token=sqlc.arg(lease_token)
AND lease_until>now() AND state=sqlc.arg(expected_state) RETURNING *;

-- name: SetAssetTrainingDeclaration :one
UPDATE asset_training_run SET output_declaration=$4,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3 AND lease_until>now() AND state='collecting' AND output_declaration IS NULL RETURNING *;

-- name: MarkProcessTrainingDispatch :one
UPDATE asset_training_run SET dispatch_attempted=true,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3 AND lease_until>now() AND state='preparing' AND process_id IS NOT NULL RETURNING id;

-- name: CancelAssetTrainingRun :one
UPDATE asset_training_run SET state='cancelling',cancel_reason=$3,poll_at=now(),updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND state IN ('queued','preparing','running','collecting') RETURNING *;

-- name: RequestLeasedTrainingCancellation :one
UPDATE asset_training_run SET state='cancelling',cancel_reason=sqlc.arg(reason),error_code=sqlc.arg(reason),
 poll_at=now()+interval '10 seconds',lease_token=NULL,lease_until=NULL,updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND id=sqlc.arg(id) AND lease_token=sqlc.arg(lease_token)
AND lease_until>now() AND state=sqlc.arg(expected_state) RETURNING id;

-- name: ReconcileProcessTrainingRunSoon :one
UPDATE asset_training_run SET poll_at=now()
WHERE workspace_id=$1 AND id=$2 AND process_id IS NOT NULL
AND state IN ('preparing','running','collecting','cancelling') RETURNING id;

-- name: ListAssetEvaluations :many
SELECT * FROM asset_evaluation WHERE workspace_id=$1 AND model_version_id=$2 ORDER BY created_at,id LIMIT 100;

-- name: CreateAssetEvaluation :exec
INSERT INTO asset_evaluation(id,workspace_id,training_run_id,model_version_id,dataset_version_id,dataset_manifest,split,protocol,code_sha256,environment_sha256,device,metrics,context_digest)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (workspace_id,training_run_id) DO NOTHING;

-- name: PruneDeletedWorkspaceTrainingRun :exec
DELETE FROM asset_training_run r WHERE r.id=$1 AND r.state IN ('succeeded','failed','cancelled') AND NOT EXISTS(SELECT 1 FROM workspace w WHERE w.id=r.workspace_id);

-- name: CreateProcessTrainingRun :one
INSERT INTO asset_training_run(id,workspace_id,actor_id,client_token,runner_id,spec,spec_digest,inputs,
 output_asset_id,output_version_id,process_id,plan_digest,process_context)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING *;

-- name: GetProcessTrainingRunByPlan :one
SELECT * FROM asset_training_run WHERE workspace_id=$1 AND process_id=$2 AND plan_digest=$3;

-- name: ListProcessTrainingRuns :many
SELECT * FROM asset_training_run WHERE workspace_id=$1 AND process_id=$2
AND (sqlc.narg(before_id)::uuid IS NULL OR id<sqlc.narg(before_id)::uuid)
ORDER BY id DESC LIMIT sqlc.arg(page_limit);
