CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_iteration_confirmed_source ON training_iteration (workspace_id,process_id) WHERE successor_id IS NOT NULL;
