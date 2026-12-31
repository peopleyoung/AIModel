CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_worker_onboarding_code_idx
    ON training_worker_onboarding (bootstrap_code_hash)
    WHERE bootstrap_code_hash IS NOT NULL;
