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
SELECT * FROM asset_object_receipt
WHERE store_id=$1 AND deleted_at IS NULL
AND (sqlc.narg(after_id)::uuid IS NULL OR id>sqlc.narg(after_id)::uuid)
ORDER BY id LIMIT 100;
