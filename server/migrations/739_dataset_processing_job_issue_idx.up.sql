CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dataset_processing_job_issue
    ON dataset_processing_job (workspace_id, issue_id, updated_at DESC)
    WHERE issue_id IS NOT NULL;
