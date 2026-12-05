CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS workspace_model_purpose_default_idx ON workspace_model (workspace_id, purpose) WHERE is_default;
