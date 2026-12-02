CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_feedback_sample ON training_feedback_revision (workspace_id,sample_sha256) WHERE sample_sha256 <> '';
