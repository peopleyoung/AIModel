CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_location_parent ON asset_location (workspace_id, version_id, id);
