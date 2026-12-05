CREATE INDEX CONCURRENTLY IF NOT EXISTS nuwa_extraction_published_idx ON nuwa_extraction (workspace_id, project_id, published_at DESC) WHERE published_at IS NOT NULL;
