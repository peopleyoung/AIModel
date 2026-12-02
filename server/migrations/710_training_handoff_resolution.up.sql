CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_handoff_resolution ON training_process_handoff (workspace_id,resolution_operation_id) WHERE resolution_operation_id IS NOT NULL;
