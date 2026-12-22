CREATE TABLE IF NOT EXISTS training_worker (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    node_name TEXT NOT NULL CHECK (length(node_name) BETWEEN 1 AND 120),
    hostname TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'active', 'draining', 'offline', 'revoked')),
    token_hash TEXT NOT NULL CHECK (token_hash ~ '^[a-f0-9]{64}$'),
    token_prefix TEXT NOT NULL DEFAULT '' CHECK (length(token_prefix) BETWEEN 0 AND 16),
    token_generation INTEGER NOT NULL DEFAULT 1 CHECK (token_generation > 0),
    protocol_version INTEGER NOT NULL DEFAULT 1 CHECK (protocol_version = 1),
    worker_version TEXT NOT NULL DEFAULT '',
    labels JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(labels) = 'object'),
    hardware JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(hardware) = 'object'),
    gpu_count INTEGER NOT NULL DEFAULT 0 CHECK (gpu_count BETWEEN 0 AND 16),
    max_parallel_jobs INTEGER NOT NULL DEFAULT 1 CHECK (max_parallel_jobs BETWEEN 1 AND 16),
    last_heartbeat_at TIMESTAMPTZ,
    last_claim_at TIMESTAMPTZ,
    registered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ
);
