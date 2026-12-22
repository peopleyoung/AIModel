CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_job_log_sequence_idx
    ON training_job_log (job_id, sequence);
