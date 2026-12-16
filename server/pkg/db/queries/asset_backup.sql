-- name: LockAssetStorageMaintenance :exec
SELECT pg_advisory_xact_lock(hashtextextended('multica:asset-maintenance:' || sqlc.arg(store_id)::text, 0));

-- name: CreateAssetBackupPin :exec
INSERT INTO asset_backup_pin(id,store_id,lease_until) VALUES($1,$2,$3);

-- name: RenewAssetBackupPin :one
UPDATE asset_backup_pin SET lease_until=$2 WHERE id=$1 AND lease_until>now() RETURNING id;

-- name: DeleteAssetBackupPin :exec
DELETE FROM asset_backup_pin WHERE id=$1;

-- name: CountAssetCleanupLeases :one
SELECT count(*) FROM asset_cleanup_intent WHERE store_id=$1 AND lease_until>now();

-- name: ListAssetBackupObjects :many
SELECT r.* FROM asset_object_receipt r
WHERE r.store_id=$1 AND r.deleted_at IS NULL
AND NOT EXISTS (
  SELECT 1 FROM asset_object_receipt d
  WHERE d.store_id=r.store_id AND d.object_key=r.object_key AND d.deleted_at IS NULL AND d.id<r.id
)
AND (sqlc.narg(after_id)::uuid IS NULL OR r.id>sqlc.narg(after_id)::uuid)
ORDER BY r.id LIMIT 100;
