CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_relation_version_source
    ON asset_relation (workspace_id, version_id, source_version_id);
