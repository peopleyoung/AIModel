CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_feedback_deployment ON training_feedback_revision (workspace_id,process_id,deployment_id,feedback_id,revision DESC);
