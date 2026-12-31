CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_evaluation_model_version
    ON asset_evaluation (workspace_id, model_version_id, created_at DESC, id DESC);
