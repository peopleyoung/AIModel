CREATE INDEX CONCURRENTLY IF NOT EXISTS workspace_capability_policy_list_idx
    ON workspace_capability_policy (workspace_id, status, policy_id, version_num DESC);
