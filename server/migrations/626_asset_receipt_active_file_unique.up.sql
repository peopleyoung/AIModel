CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_receipt_active_file_unique ON asset_object_receipt (workspace_id, file_id) WHERE detached_at IS NULL AND deleted_at IS NULL;
