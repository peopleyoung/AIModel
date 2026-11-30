CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_file_path_unique ON asset_file (workspace_id, version_id, relative_path);
