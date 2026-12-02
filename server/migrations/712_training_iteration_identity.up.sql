CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_iteration_identity ON training_iteration (workspace_id,id);
