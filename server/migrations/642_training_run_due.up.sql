CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_training_run_due ON asset_training_run(runner_id,poll_at,id) WHERE state IN ('queued','preparing','running','collecting','cancelling');
