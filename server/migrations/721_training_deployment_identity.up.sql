CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_identity
ON training_deployment (workspace_id, id);
