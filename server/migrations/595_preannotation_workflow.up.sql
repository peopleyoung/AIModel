CREATE TABLE preannotation_workflow (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    cvat_task_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'inventory'
        CHECK (status IN ('inventory', 'annotating', 'validating', 'importing', 'verifying', 'ready_for_human_review', 'paused', 'failed', 'cancelled')),
    source_manifest_sha256 TEXT NOT NULL CHECK (length(source_manifest_sha256) = 64),
    label_spec JSONB NOT NULL,
    model_config_sha256 TEXT NOT NULL CHECK (length(model_config_sha256) = 64),
    expected_items INTEGER NOT NULL CHECK (expected_items > 0),
    lease_token UUID,
    lease_expires_at TIMESTAMPTZ,
    next_attempt_at TIMESTAMPTZ,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    import_idempotency_key TEXT,
    import_request_id TEXT,
    import_receipt JSONB,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE preannotation_item (
    workflow_id UUID NOT NULL,
    attachment_id UUID NOT NULL,
    filename TEXT NOT NULL,
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
    frame_index INTEGER NOT NULL CHECK (frame_index >= 0),
    width INTEGER NOT NULL CHECK (width > 0),
    height INTEGER NOT NULL CHECK (height > 0),
    status TEXT NOT NULL DEFAULT 'unread'
        CHECK (status IN ('unread', 'processing', 'detected', 'no_detection', 'needs_review', 'failed')),
    coverage JSONB NOT NULL DEFAULT '[]'::jsonb,
    annotations JSONB NOT NULL DEFAULT '[]'::jsonb,
    attempt_count INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    lease_token UUID,
    lease_expires_at TIMESTAMPTZ,
    next_attempt_at TIMESTAMPTZ,
    error TEXT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE preannotation_unit (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    workflow_id UUID NOT NULL,
    attachment_id UUID NOT NULL,
    ordinal INTEGER NOT NULL CHECK (ordinal >= 0),
    region JSONB NOT NULL,
    task_id UUID,
    status TEXT NOT NULL DEFAULT 'unread' CHECK (status IN ('unread', 'processing', 'detected', 'no_detection', 'needs_review', 'failed')),
    attempt_count INTEGER NOT NULL DEFAULT 0,
    result JSONB,
    result_digest TEXT,
    error TEXT,
    next_attempt_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE preannotation_workflow ADD COLUMN source_issue_id UUID NOT NULL;
ALTER TABLE preannotation_workflow ADD COLUMN accountable_user_id UUID NOT NULL;
ALTER TABLE preannotation_workflow ADD COLUMN connection_name TEXT NOT NULL;
ALTER TABLE preannotation_workflow ADD COLUMN active_unit_id UUID;
ALTER TABLE preannotation_workflow ADD COLUMN cvat_baseline JSONB NOT NULL;
ALTER TABLE preannotation_workflow ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE preannotation_workflow ADD COLUMN model_config JSONB NOT NULL;
ALTER TABLE preannotation_workflow ADD COLUMN instructions TEXT NOT NULL;
