CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_feedback_operation ON training_feedback_revision (workspace_id,operation_id);
