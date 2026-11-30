CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_upload_workspace ON asset_upload_session (workspace_id, state, expires_at);
