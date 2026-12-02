CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_process_retry ON training_process (workspace_id,client_token);
