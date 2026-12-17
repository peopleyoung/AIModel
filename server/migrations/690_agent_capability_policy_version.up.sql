CREATE TABLE IF NOT EXISTS agent_capability_policy_version (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL,
    agent_id        UUID NOT NULL,
    version_num     INT NOT NULL,
    schema_version  INT NOT NULL DEFAULT 2,
    title           TEXT NOT NULL DEFAULT '',
    description     TEXT NOT NULL DEFAULT '',
    source_format   TEXT NOT NULL,
    raw_source      TEXT NOT NULL,
    compiled_policy JSONB NOT NULL,
    content_sha256  TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'active',
    created_by      UUID,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
