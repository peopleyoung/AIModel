CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_approval
ON training_deployment (workspace_id, review_id) WHERE batch_index=0 AND state <> 'blocked';
