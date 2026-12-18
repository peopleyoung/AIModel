CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dataset_processing_job_status_queue
    ON dataset_processing_job (status, created_at ASC)
    WHERE status IN ('queued', 'running');
