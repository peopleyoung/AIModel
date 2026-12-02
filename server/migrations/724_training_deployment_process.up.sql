CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_process
ON training_deployment (workspace_id, process_id, created_at DESC, id DESC);
