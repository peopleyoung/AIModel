CREATE TABLE IF NOT EXISTS agent_capability_policy (
    workspace_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    policy_id TEXT NOT NULL DEFAULT '',
    mode TEXT NOT NULL DEFAULT 'standard'
        CHECK (mode IN ('standard', 'strict_allowlist')),
    project_id UUID,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    revision UUID NOT NULL,
    updated_by UUID NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
