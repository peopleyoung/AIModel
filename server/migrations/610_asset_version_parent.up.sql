CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_version_parent ON asset_version (workspace_id, asset_id, created_at DESC, id DESC);
