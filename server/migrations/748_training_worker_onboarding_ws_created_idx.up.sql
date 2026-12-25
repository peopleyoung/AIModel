CREATE INDEX CONCURRENTLY IF NOT EXISTS training_worker_onboarding_ws_created_idx
    ON training_worker_onboarding (workspace_id, created_at DESC);
