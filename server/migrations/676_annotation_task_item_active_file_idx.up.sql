CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS annotation_task_item_active_file_idx ON annotation_task_item (version_id, asset_file_id) WHERE active_lock = true;
