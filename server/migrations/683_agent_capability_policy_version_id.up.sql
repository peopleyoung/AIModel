ALTER TABLE agent_capability_policy
    ADD COLUMN IF NOT EXISTS policy_version_id UUID;
