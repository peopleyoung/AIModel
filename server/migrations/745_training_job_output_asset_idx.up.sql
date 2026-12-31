CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_job_output_asset
    ON training_job (workspace_id, output_asset_id, created_at DESC)
    WHERE output_asset_id IS NOT NULL;
