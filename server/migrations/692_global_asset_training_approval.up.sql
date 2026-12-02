CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_approval_global ON asset_training_approval(workspace_id,version_id,manifest_digest) WHERE process_id IS NULL AND revoked_at IS NULL;
