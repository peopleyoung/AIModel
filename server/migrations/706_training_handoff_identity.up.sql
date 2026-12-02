CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_handoff_identity ON training_process_handoff (workspace_id,id);
