CREATE TABLE nuwa_extraction (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    chat_session_id UUID NOT NULL,
    project_id UUID,
    creator_id UUID NOT NULL,
    domain TEXT NOT NULL,
    engine_version TEXT NOT NULL,
    embedding_config BYTEA NOT NULL,
    dimensions INTEGER NOT NULL DEFAULT 0,
    materials JSONB NOT NULL,
    stage TEXT NOT NULL DEFAULT 'preparing',
    revision INTEGER NOT NULL DEFAULT 1,
    result JSONB NOT NULL DEFAULT '{}',
    candidate JSONB,
    published_catalog JSONB,
    published_by UUID,
    published_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE nuwa_agent_config (
    workspace_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    extraction_enabled BOOLEAN NOT NULL,
    binding JSONB NOT NULL,
    revision UUID NOT NULL
);
