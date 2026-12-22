CREATE INDEX CONCURRENTLY IF NOT EXISTS training_worker_workspace_state_idx
    ON training_worker (workspace_id, state, last_heartbeat_at);
