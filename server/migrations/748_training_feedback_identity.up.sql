CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_feedback_revision ON training_feedback_revision (workspace_id,feedback_id,revision DESC);
