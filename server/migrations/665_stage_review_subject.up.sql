CREATE INDEX CONCURRENTLY IF NOT EXISTS stage_review_subject ON stage_review (workspace_id, subject_type, subject_id, created_at, id);
