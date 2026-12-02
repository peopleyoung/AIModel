CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stage_review_event_operation ON stage_review_event (workspace_id, operation_id);
