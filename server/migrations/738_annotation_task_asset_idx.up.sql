CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_annotation_task_asset
    ON annotation_task (workspace_id, asset_id, updated_at DESC);
