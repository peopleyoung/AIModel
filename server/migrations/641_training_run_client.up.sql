CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_training_run_client ON asset_training_run(workspace_id,actor_id,client_token);
