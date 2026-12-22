CREATE TABLE IF NOT EXISTS training_job_metric (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    job_id UUID NOT NULL,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    epoch INTEGER NOT NULL DEFAULT 0 CHECK (epoch >= 0),
    step INTEGER NOT NULL DEFAULT 0 CHECK (step >= 0),
    split TEXT NOT NULL DEFAULT '' CHECK (split IN ('', 'train', 'val', 'test', 'system')),
    metric_name TEXT NOT NULL CHECK (length(metric_name) BETWEEN 1 AND 120),
    metric_value DOUBLE PRECISION NOT NULL,
    unit TEXT NOT NULL DEFAULT '',
    payload JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
