CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stage_review_policy_identity ON stage_review_policy (workspace_id, checkpoint, revision);
