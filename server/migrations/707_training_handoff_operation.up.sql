CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_handoff_operation ON training_process_handoff (workspace_id,operation_id);
