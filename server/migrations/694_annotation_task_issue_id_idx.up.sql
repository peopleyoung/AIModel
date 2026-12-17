CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_annotation_task_issue_id
    ON annotation_task (workspace_id, issue_id, updated_at DESC)
    WHERE issue_id IS NOT NULL;
