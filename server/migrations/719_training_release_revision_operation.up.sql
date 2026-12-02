CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_release_revision_operation
ON training_release_revision (workspace_id, operation_id);
