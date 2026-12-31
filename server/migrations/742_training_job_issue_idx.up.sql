CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_job_issue
    ON training_job (workspace_id, issue_id, updated_at DESC)
    WHERE issue_id IS NOT NULL;
