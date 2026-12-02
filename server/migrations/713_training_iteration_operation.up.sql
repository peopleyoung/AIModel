CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_iteration_operation ON training_iteration (workspace_id,operation_id);
