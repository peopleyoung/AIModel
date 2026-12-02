CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_handoff_history ON training_process_handoff (workspace_id,process_id,id DESC);
