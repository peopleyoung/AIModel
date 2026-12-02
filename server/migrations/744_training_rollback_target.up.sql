CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_rollback_target ON training_rollback (workspace_id,target_environment,target_service,verified_at DESC)
WHERE state='verified';
