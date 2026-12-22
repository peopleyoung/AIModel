CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_job_operation_idx
    ON training_job (workspace_id, operation_id) WHERE operation_id <> '';
