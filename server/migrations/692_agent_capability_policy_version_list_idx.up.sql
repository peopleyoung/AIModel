CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_capability_policy_version_list_idx
    ON agent_capability_policy_version (workspace_id, agent_id, version_num DESC);
