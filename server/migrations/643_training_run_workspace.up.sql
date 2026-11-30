CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_run_workspace ON asset_training_run(workspace_id,id DESC);
