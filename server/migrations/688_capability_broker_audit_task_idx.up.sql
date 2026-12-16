CREATE INDEX CONCURRENTLY IF NOT EXISTS capability_broker_audit_task_idx
    ON capability_broker_audit (workspace_id, task_id, created_at DESC);
