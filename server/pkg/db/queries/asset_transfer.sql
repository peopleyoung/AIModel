-- name: LockAssetTransferWorkspace :one
SELECT id FROM workspace WHERE id=$1 FOR UPDATE;

-- name: LockAssetTransferMember :one
SELECT * FROM member WHERE workspace_id=$1 AND user_id=$2 FOR SHARE;

-- name: GetAssetFile :one
SELECT * FROM asset_file WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND id=$4;

-- name: GetAssetUploadByToken :one
SELECT * FROM asset_upload_session WHERE workspace_id=$1 AND actor_id=$2 AND client_token=$3;

-- name: GetAssetUpload :one
SELECT * FROM asset_upload_session WHERE workspace_id=$1 AND id=$2;

-- name: LockAssetUpload :one
SELECT * FROM asset_upload_session WHERE workspace_id=$1 AND id=$2 FOR UPDATE;

-- name: AssetStorageUsage :one
SELECT
 (COALESCE((SELECT sum(u.expected_size) FROM asset_upload_session u WHERE u.workspace_id=sqlc.arg(workspace_id) AND u.state<>'complete' AND u.cleaned_at IS NULL),0)
 -- Receipts may share one stored object (annotation publish links the source
 -- version's bytes), so count each physical object once.
 +COALESCE((SELECT sum(o.size_bytes) FROM (SELECT DISTINCT ON (r.store_id,r.object_key) r.size_bytes FROM asset_object_receipt r WHERE r.workspace_id=sqlc.arg(workspace_id) AND r.deleted_at IS NULL ORDER BY r.store_id,r.object_key) o),0))::bigint AS reserved_bytes,
 (SELECT count(*) FROM asset_upload_session u WHERE u.workspace_id=sqlc.arg(workspace_id) AND u.state IN ('initializing','uploading','sealing'))::bigint AS active_uploads;

-- name: CreateAssetUpload :one
INSERT INTO asset_upload_session (id,workspace_id,asset_id,version_id,file_id,actor_id,client_token,revision,store_id,object_key,expected_size,expected_sha256,part_size,part_count,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING *;

-- name: ClaimAssetUpload :one
UPDATE asset_upload_session SET state=sqlc.arg(state),lease_token=sqlc.arg(lease_token),lease_until=sqlc.arg(lease_until),updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND id=sqlc.arg(id)
AND state IN ('initializing','uploading','sealing') AND expires_at>now()
AND (lease_until IS NULL OR lease_until<now()) RETURNING *;

-- name: FinishAssetUploadInitialization :one
UPDATE asset_upload_session SET state='uploading',backend_upload_id=$4,lease_token=NULL,lease_until=NULL,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3 AND state='initializing' AND expires_at>now() RETURNING *;

-- name: ListAssetUploadParts :many
SELECT * FROM asset_upload_part WHERE workspace_id=$1 AND upload_id=$2 ORDER BY part_number;

-- name: GetAssetUploadPart :one
SELECT * FROM asset_upload_part WHERE workspace_id=$1 AND upload_id=$2 AND part_number=$3;

-- name: ClaimAssetUploadPart :one
INSERT INTO asset_upload_part (workspace_id,upload_id,part_number,size_bytes,sha256,state,lease_token,lease_until)
VALUES ($1,$2,$3,$4,$5,'writing',$6,$7)
ON CONFLICT (workspace_id,upload_id,part_number) DO UPDATE
SET state='writing',lease_token=EXCLUDED.lease_token,lease_until=EXCLUDED.lease_until,updated_at=now()
WHERE asset_upload_part.state='writing' AND asset_upload_part.lease_until<now()
AND asset_upload_part.size_bytes=EXCLUDED.size_bytes AND asset_upload_part.sha256=EXCLUDED.sha256 RETURNING *;

-- name: ReleaseAssetUploadPartLease :exec
UPDATE asset_upload_part SET lease_until=now()-interval '1 second',updated_at=now()
WHERE workspace_id=$1 AND upload_id=$2 AND part_number=$3 AND lease_token=$4 AND state='writing';

-- name: CompleteAssetUploadPart :one
UPDATE asset_upload_part SET state='complete',etag=$5,lease_token=NULL,lease_until=NULL,updated_at=now()
WHERE workspace_id=$1 AND upload_id=$2 AND part_number=$3 AND lease_token=$4 AND state='writing' RETURNING *;

-- name: ReleaseAssetUploadLease :exec
UPDATE asset_upload_session SET lease_token=NULL,lease_until=NULL,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3;

-- name: FinishAssetUpload :one
UPDATE asset_upload_session SET state='complete',lease_token=NULL,lease_until=NULL,completed_at=now(),updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND lease_token=$3 AND state='sealing' AND expires_at>now() RETURNING *;

-- name: CancelAssetUpload :one
UPDATE asset_upload_session SET state='cancelled',updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND state IN ('initializing','uploading','sealing','cancelled') RETURNING *;

-- name: ExpireAssetUploads :many
UPDATE asset_upload_session SET state='expired',updated_at=now()
WHERE asset_upload_session.id IN (SELECT u.id FROM asset_upload_session u WHERE u.store_id=$1 AND u.state IN ('initializing','uploading','sealing') AND u.expires_at<=now()
AND (u.lease_until IS NULL OR u.lease_until<now()) ORDER BY u.expires_at LIMIT 100 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: CreateAssetObjectReceipt :one
INSERT INTO asset_object_receipt (id,workspace_id,asset_id,version_id,file_id,store_id,object_key,size_bytes,sha256)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING *;

-- name: GetActiveAssetObjectReceipt :one
SELECT * FROM asset_object_receipt WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND file_id=$4 AND detached_at IS NULL AND deleted_at IS NULL;

-- name: ListActiveAssetObjectReceipts :many
SELECT * FROM asset_object_receipt WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND detached_at IS NULL AND deleted_at IS NULL ORDER BY file_id;

-- name: ListActiveAssetObjectReceiptsByFiles :many
SELECT * FROM asset_object_receipt
WHERE workspace_id=$1
  AND asset_id=$2
  AND version_id=$3
  AND file_id=ANY(sqlc.arg(file_ids)::uuid[])
  AND detached_at IS NULL
  AND deleted_at IS NULL;

-- name: BulkCopyAnnotatedSourceReceipts :execrows
WITH mapping AS (
  SELECT
    unnest(sqlc.arg(new_receipt_ids)::uuid[]) AS new_receipt_id,
    unnest(sqlc.arg(new_file_ids)::uuid[]) AS new_file_id,
    unnest(sqlc.arg(source_file_ids)::uuid[]) AS source_file_id
)
INSERT INTO asset_object_receipt (
  id, workspace_id, asset_id, version_id, file_id,
  store_id, object_key, size_bytes, sha256
)
SELECT
  m.new_receipt_id,
  sqlc.arg(workspace_id),
  sqlc.arg(asset_id),
  sqlc.arg(target_version_id),
  m.new_file_id,
  sr.store_id,
  sr.object_key,
  sr.size_bytes,
  sr.sha256
FROM mapping m
JOIN asset_object_receipt sr
  ON sr.workspace_id = sqlc.arg(workspace_id)
 AND sr.asset_id = sqlc.arg(asset_id)
 AND sr.version_id = sqlc.arg(source_version_id)
 AND sr.file_id = m.source_file_id
 AND sr.detached_at IS NULL
 AND sr.deleted_at IS NULL;

-- name: DetachAssetObjectReceiptsExcept :many
UPDATE asset_object_receipt SET detached_at=now()
WHERE workspace_id=$1 AND asset_id=$2 AND version_id=$3 AND NOT(file_id=ANY(sqlc.arg(keep_ids)::uuid[]))
AND detached_at IS NULL AND deleted_at IS NULL RETURNING *;

-- name: VerifyAssetFile :exec
UPDATE asset_file SET verification_status='verified'
WHERE workspace_id=$1 AND id=$2 AND size_bytes=$3 AND sha256=$4;

-- name: SetAssetManifestEvidence :one
UPDATE asset_version SET verification_status=$4,manifest_digest=$5,verified_at=$6
WHERE workspace_id=$1 AND asset_id=$2 AND id=$3 RETURNING *;

-- name: ScheduleAssetCleanup :exec
INSERT INTO asset_cleanup_intent (id,workspace_id,store_id,object_key,backend_upload_id,not_before)
VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (id) DO UPDATE SET not_before=GREATEST(asset_cleanup_intent.not_before,EXCLUDED.not_before),state='pending',mode='object',lease_token=NULL,lease_until=NULL,completed_at=NULL,updated_at=now();

-- name: ScheduleAssetStagingCleanup :exec
INSERT INTO asset_cleanup_intent (id,workspace_id,store_id,object_key,backend_upload_id,not_before,mode)
VALUES ($1,$2,$3,$4,$5,now(),'staging') ON CONFLICT (id) DO NOTHING;

-- name: ClaimAssetCleanup :one
UPDATE asset_cleanup_intent SET state='deleting',lease_token=sqlc.arg(lease_token),lease_until=sqlc.arg(lease_until),attempts=attempts+1,updated_at=now()
WHERE asset_cleanup_intent.id=(SELECT c.id FROM asset_cleanup_intent c WHERE c.store_id=sqlc.arg(store_id) AND NOT EXISTS (SELECT 1 FROM asset_backup_pin b WHERE b.store_id=c.store_id AND b.lease_until>now()) AND c.state<>'complete' AND c.not_before<=now()
AND (c.lease_until IS NULL OR c.lease_until<now()) ORDER BY c.not_before,c.id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING *;

-- name: AssetObjectInUse :one
SELECT EXISTS (
 SELECT 1 FROM asset_object_receipt r WHERE r.store_id=sqlc.arg(store_id) AND r.object_key=sqlc.arg(object_key) AND r.detached_at IS NULL AND r.deleted_at IS NULL AND sqlc.arg(include_receipts)::boolean
 UNION ALL SELECT 1 FROM asset_upload_session u WHERE u.store_id=sqlc.arg(store_id) AND u.object_key=sqlc.arg(object_key) AND u.state IN ('initializing','uploading','sealing') AND u.expires_at>now()
 UNION ALL SELECT 1 FROM asset_upload_session u WHERE u.store_id=sqlc.arg(store_id) AND u.object_key=sqlc.arg(object_key) AND u.lease_until>now()
 UNION ALL SELECT 1 FROM asset_upload_part p JOIN asset_upload_session u ON u.workspace_id=p.workspace_id AND u.id=p.upload_id
 WHERE u.store_id=sqlc.arg(store_id) AND u.object_key=sqlc.arg(object_key) AND p.lease_until>now()
) AS in_use;

-- name: FinishAssetCleanup :exec
WITH completed AS (
 UPDATE asset_cleanup_intent SET state='complete',completed_at=now(),lease_token=NULL,lease_until=NULL,updated_at=now()
 WHERE asset_cleanup_intent.id=$1 AND asset_cleanup_intent.lease_token=$2 RETURNING store_id,object_key,mode
), receipts AS (
 UPDATE asset_object_receipt r SET deleted_at=now() FROM completed c
 WHERE r.store_id=c.store_id AND r.object_key=c.object_key AND r.detached_at IS NOT NULL AND c.mode='object'
)
UPDATE asset_upload_session u SET cleaned_at=now() FROM completed c
WHERE u.store_id=c.store_id AND u.object_key=c.object_key AND u.state IN ('cancelled','expired') AND c.mode='object';

-- name: RetryAssetCleanup :exec
UPDATE asset_cleanup_intent SET state='pending',not_before=$3,lease_until=NULL,lease_token=NULL,updated_at=now()
WHERE id=$1 AND lease_token=$2;

-- name: CompleteAssetCleanupIntents :execrows
-- Annotation publish registers cleanup for the objects it writes before its
-- transaction, so a failed or crashed publish leaves no orphans. The publish
-- transaction completes them on success; otherwise the sweeper would find the
-- objects in use and retry the intents hourly forever.
UPDATE asset_cleanup_intent SET state='complete',completed_at=now(),lease_token=NULL,lease_until=NULL,updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND id=ANY(sqlc.arg(ids)::uuid[]) AND state='pending';

-- name: ListAssetUploadsByActor :many
SELECT * FROM asset_upload_session
WHERE workspace_id=$1 AND actor_id=$2 AND asset_id=$3 AND version_id=$4
AND state IN ('initializing','uploading','sealing') AND expires_at>now()
AND (sqlc.narg(before_id)::uuid IS NULL OR (created_at,id)<(sqlc.narg(before_time)::timestamptz,sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC,id DESC LIMIT sqlc.arg(page_limit);

-- name: BindAssetUploadAttachmentSource :one
UPDATE asset_upload_session SET source_kind='attachment',source_reference_id=$3,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND state IN ('initializing','uploading')
AND ((source_kind='' AND source_reference_id IS NULL) OR (source_kind='attachment' AND source_reference_id=$3)) RETURNING *;
