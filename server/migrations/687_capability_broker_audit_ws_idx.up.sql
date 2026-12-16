CREATE INDEX CONCURRENTLY IF NOT EXISTS capability_broker_audit_ws_idx
    ON capability_broker_audit (workspace_id, created_at DESC, id DESC);
