CREATE INDEX CONCURRENTLY IF NOT EXISTS capability_broker_audit_agent_idx
    ON capability_broker_audit (workspace_id, agent_id, created_at DESC);
