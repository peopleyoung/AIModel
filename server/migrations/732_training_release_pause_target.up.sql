CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_release_pause_active_target
ON training_release_pause (workspace_id, target_environment, target_service) WHERE resumed_at IS NULL;
