CREATE TABLE IF NOT EXISTS capability_broker_audit (
    id                UUID PRIMARY KEY,
    workspace_id      UUID NOT NULL,
    task_id           UUID NOT NULL,
    agent_id          UUID NOT NULL,
    policy_id         TEXT NOT NULL,
    policy_version_id UUID,
    policy_digest     TEXT NOT NULL,
    server_id         UUID,
    server_name       TEXT NOT NULL,
    tool_name         TEXT NOT NULL,
    schema_digest     TEXT NOT NULL DEFAULT '',
    arguments_sha256  TEXT NOT NULL,
    arguments_preview TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL CHECK (status IN (
                          'allowed', 'denied_policy', 'denied_schema',
                          'denied_drift', 'denied_limit', 'denied_claim',
                          'credential_revoked', 'upstream_error'
                      )),
    error_code        TEXT NOT NULL DEFAULT '',
    duration_ms       INT  NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
