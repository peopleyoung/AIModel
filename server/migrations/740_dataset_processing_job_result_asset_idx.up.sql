CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dataset_processing_job_result_asset
    ON dataset_processing_job (workspace_id, result_asset_id, updated_at DESC)
    WHERE result_asset_id IS NOT NULL;
