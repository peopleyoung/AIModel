CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_plan_revision_operation ON training_plan_revision(workspace_id,operation_id);
