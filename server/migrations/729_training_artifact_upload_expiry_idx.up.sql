CREATE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_expiry_idx
    ON training_artifact_upload (state, expires_at);
