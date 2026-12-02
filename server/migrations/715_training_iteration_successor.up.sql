CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_iteration_successor ON training_iteration (workspace_id,successor_id) WHERE successor_id IS NOT NULL;
