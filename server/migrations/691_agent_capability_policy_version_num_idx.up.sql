CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS agent_capability_policy_version_num_idx
    ON agent_capability_policy_version (agent_id, version_num);
