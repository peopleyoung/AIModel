CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_approval_active ON asset_training_approval(workspace_id,version_id,manifest_digest) WHERE revoked_at IS NULL;
