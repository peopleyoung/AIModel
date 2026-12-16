CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS workspace_capability_policy_version_idx
    ON workspace_capability_policy (workspace_id, policy_id, version_num);
