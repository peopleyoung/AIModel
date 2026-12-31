CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_job_dataset_asset
    ON training_job (workspace_id, dataset_asset_id, created_at DESC);
