CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_release_revision_identity
ON training_release_revision (workspace_id, process_id, revision);
