CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_process_revision_retry ON training_process_revision (workspace_id,operation_id);
