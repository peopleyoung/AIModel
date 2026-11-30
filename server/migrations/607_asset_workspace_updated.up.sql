CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_workspace_updated ON asset (workspace_id, updated_at DESC, id DESC);
