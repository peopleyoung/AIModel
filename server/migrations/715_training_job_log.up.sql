CREATE TABLE IF NOT EXISTS training_job_log (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    job_id UUID NOT NULL,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    level TEXT NOT NULL DEFAULT 'info' CHECK (level IN ('debug', 'info', 'warn', 'error')),
    stage TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL CHECK (length(message) BETWEEN 1 AND 32768),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
