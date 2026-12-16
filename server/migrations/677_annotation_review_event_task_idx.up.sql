CREATE INDEX CONCURRENTLY IF NOT EXISTS annotation_review_event_task_idx ON annotation_review_event (task_id, created_at ASC);
