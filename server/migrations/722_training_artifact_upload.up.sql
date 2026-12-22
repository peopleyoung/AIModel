CREATE TABLE IF NOT EXISTS training_artifact_upload (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    job_id UUID NOT NULL,
    file_id UUID NOT NULL,
    relative_path TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 512),
    role TEXT NOT NULL CHECK (length(role) BETWEEN 1 AND 100),
    store_id TEXT NOT NULL,
    object_key TEXT NOT NULL,
    expected_size BIGINT NOT NULL CHECK (expected_size >= 0),
    expected_sha256 TEXT NOT NULL CHECK (expected_sha256 ~ '^[a-f0-9]{64}$'),
    part_size BIGINT NOT NULL CHECK (part_size BETWEEN 5242880 AND 67108864),
    part_count INTEGER NOT NULL CHECK (part_count BETWEEN 1 AND 10000),
    state TEXT NOT NULL DEFAULT 'initializing'
        CHECK (state IN ('initializing', 'uploading', 'sealing', 'complete', 'cancelled', 'expired')),
    backend_upload_id TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ,
    cleaned_at TIMESTAMPTZ
);
