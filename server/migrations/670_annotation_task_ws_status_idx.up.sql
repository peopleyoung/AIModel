CREATE INDEX CONCURRENTLY IF NOT EXISTS annotation_task_ws_status_idx ON annotation_task (workspace_id, status, updated_at DESC);
