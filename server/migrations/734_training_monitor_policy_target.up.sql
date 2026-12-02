CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_monitor_policy_target
ON training_monitor_policy (workspace_id, target_environment, target_service);
