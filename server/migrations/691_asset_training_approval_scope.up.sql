CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_approval_scope ON asset_training_approval(workspace_id,process_id,scope_digest) WHERE process_id IS NOT NULL AND revoked_at IS NULL;
