CREATE TABLE IF NOT EXISTS training_artifact_upload_part (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    upload_id UUID NOT NULL,
    part_number INTEGER NOT NULL CHECK (part_number BETWEEN 1 AND 10000),
    size_bytes BIGINT NOT NULL CHECK (size_bytes BETWEEN 0 AND 67108864),
    sha256 TEXT NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    etag TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('writing', 'complete')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
