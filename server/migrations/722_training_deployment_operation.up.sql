CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_operation
ON training_deployment (workspace_id, operation_id);
