CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_handoff_target ON training_process_handoff (workspace_id,task_id,id DESC);
