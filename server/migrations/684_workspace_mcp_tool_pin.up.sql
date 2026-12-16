CREATE TABLE IF NOT EXISTS workspace_mcp_tool_pin (
    id              UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL,
    server_id       UUID NOT NULL,
    tool_name       TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    input_schema    JSONB NOT NULL,
    schema_digest   TEXT NOT NULL,
    risk            TEXT NOT NULL DEFAULT 'read' CHECK (risk IN ('read', 'write', 'compute')),
    approved        BOOLEAN NOT NULL DEFAULT false,
    pinned_by       UUID NOT NULL,
    pinned_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
