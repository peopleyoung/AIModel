CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_monitor_signal_kind_time
ON training_monitor_signal (workspace_id, deployment_id, kind, observed_at DESC);
