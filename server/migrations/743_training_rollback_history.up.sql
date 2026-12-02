CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_rollback_history ON training_rollback (workspace_id,process_id,deployment_id,created_at DESC,id DESC);
