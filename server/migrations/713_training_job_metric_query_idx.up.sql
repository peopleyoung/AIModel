CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_metric_query_idx
    ON training_job_metric (workspace_id, job_id, sequence);
