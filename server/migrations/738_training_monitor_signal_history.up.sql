CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_monitor_signal_recorded
ON training_monitor_signal (workspace_id, deployment_id, recorded_at DESC, signal_id);
