CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_run_process_plan ON asset_training_run(workspace_id,process_id,plan_digest) WHERE process_id IS NOT NULL;
