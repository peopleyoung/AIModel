CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_monitor_signal_identity
ON training_monitor_signal (workspace_id, deployment_id, signal_id);
