CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dataset_processing_job_target_asset
    ON dataset_processing_job (workspace_id, target_asset_id, updated_at DESC)
    WHERE target_asset_id IS NOT NULL;
