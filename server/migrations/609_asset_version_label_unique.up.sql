CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_version_label_unique ON asset_version (workspace_id, asset_id, label);
