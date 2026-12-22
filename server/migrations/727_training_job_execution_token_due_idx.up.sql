CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_execution_token_due_idx
    ON training_job (execution_token_expires_at) WHERE execution_token_hash <> '';
