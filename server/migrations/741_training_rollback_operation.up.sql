CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_rollback_operation ON training_rollback (workspace_id,operation_id) WHERE operation_id IS NOT NULL;
