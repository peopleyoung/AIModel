CREATE TABLE IF NOT EXISTS workspace_capability_policy (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL,
    policy_id       TEXT NOT NULL,
    version_num     INT  NOT NULL CHECK (version_num >= 1),
    schema_version  INT  NOT NULL,
    title           TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    source_format   TEXT NOT NULL CHECK (source_format IN ('yaml', 'json')),
    raw_source      TEXT NOT NULL,
    compiled_policy JSONB NOT NULL,
    content_sha256  TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deprecated')),
    created_by      UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
