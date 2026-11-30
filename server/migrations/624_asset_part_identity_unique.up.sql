CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_part_identity_unique ON asset_upload_part (workspace_id, upload_id, part_number);
