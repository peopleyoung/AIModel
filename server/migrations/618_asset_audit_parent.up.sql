CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_audit_parent ON asset_audit (workspace_id, asset_id, created_at DESC, id DESC);
