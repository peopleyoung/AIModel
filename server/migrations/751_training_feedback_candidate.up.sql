CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_feedback_candidate ON training_feedback_revision (workspace_id,candidate_version_id,feedback_id)
WHERE candidate_version_id IS NOT NULL;
