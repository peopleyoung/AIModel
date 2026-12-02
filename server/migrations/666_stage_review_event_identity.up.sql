CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stage_review_event_identity ON stage_review_event (workspace_id, review_id, sequence);
