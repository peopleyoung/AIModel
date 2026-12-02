CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_rollback_identity ON training_rollback (workspace_id,id);
