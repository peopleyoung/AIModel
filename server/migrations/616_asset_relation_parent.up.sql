CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_relation_parent ON asset_relation (workspace_id, asset_id, version_id);
