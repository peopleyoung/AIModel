CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_queue_idx
    ON training_job (workspace_id, priority DESC, created_at, id) WHERE status = 'queued';
