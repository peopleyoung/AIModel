CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_iteration_history ON training_iteration (workspace_id,process_id,id DESC);
