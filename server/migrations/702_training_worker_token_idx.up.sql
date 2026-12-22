CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_worker_token_idx
    ON training_worker (token_hash);
