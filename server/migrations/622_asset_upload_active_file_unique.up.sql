CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_upload_active_file_unique ON asset_upload_session (workspace_id, file_id) WHERE state IN ('initializing','uploading','sealing');
