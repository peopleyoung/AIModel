CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dataset_processing_job_ws_created
    ON dataset_processing_job (workspace_id, created_at DESC, id DESC);
