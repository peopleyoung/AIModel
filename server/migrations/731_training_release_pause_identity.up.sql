CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_release_pause_identity
ON training_release_pause (workspace_id, id);
