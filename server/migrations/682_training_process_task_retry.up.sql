CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_process_task_retry ON training_process_task (workspace_id,operation_id);
