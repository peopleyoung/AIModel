CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_upload_client_unique ON asset_upload_session (workspace_id, actor_id, client_token);
