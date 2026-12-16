CREATE INDEX CONCURRENTLY IF NOT EXISTS annotation_task_assignee_idx ON annotation_task (workspace_id, annotator_id, status);
