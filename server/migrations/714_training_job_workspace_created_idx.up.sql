CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_workspace_created_idx
    ON training_job (workspace_id, created_at DESC, id DESC);
