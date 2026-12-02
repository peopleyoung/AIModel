CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_deployment_approval_batch
ON training_deployment (workspace_id, review_id, batch_index) WHERE state <> 'blocked';
