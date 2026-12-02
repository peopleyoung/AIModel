CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_plan_revision_identity ON training_plan_revision(workspace_id,process_id,revision);
