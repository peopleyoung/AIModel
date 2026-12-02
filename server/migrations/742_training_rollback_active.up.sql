CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_rollback_active ON training_rollback (workspace_id,pause_id)
WHERE state IN ('dispatching','accepted','recovering','partial','unknown','failed','verified');
