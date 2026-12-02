CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_release_resume_operation
ON training_release_pause (workspace_id,resume_operation_id) WHERE resume_operation_id IS NOT NULL;
