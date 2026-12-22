CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_job_metric_sequence_idx
    ON training_job_metric (job_id, sequence, metric_name);
