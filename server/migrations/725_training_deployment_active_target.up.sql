CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_active_target
ON training_deployment (workspace_id, target_environment, target_service)
WHERE state IN ('dispatching', 'accepted', 'deploying', 'unknown', 'unhealthy');
