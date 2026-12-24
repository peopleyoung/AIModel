CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_job_base_model_asset
    ON training_job (workspace_id, base_model_asset_id, created_at DESC)
    WHERE base_model_asset_id IS NOT NULL;
