CREATE INDEX CONCURRENTLY IF NOT EXISTS annotation_task_reviewer_idx ON annotation_task (workspace_id, reviewer_id, status);
