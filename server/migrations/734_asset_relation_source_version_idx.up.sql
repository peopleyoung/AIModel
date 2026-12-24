CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_relation_source_version
    ON asset_relation (workspace_id, source_version_id, version_id);
