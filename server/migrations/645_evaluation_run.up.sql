CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_evaluation_run ON asset_evaluation(workspace_id,training_run_id);
