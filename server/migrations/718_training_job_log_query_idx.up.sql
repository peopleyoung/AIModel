CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_log_query_idx
    ON training_job_log (workspace_id, job_id, sequence);
