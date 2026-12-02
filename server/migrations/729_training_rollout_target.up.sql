CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_target
ON training_deployment (workspace_id, target_environment, target_service, created_at DESC, id DESC);
