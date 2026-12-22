CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_worker_lease_idx
    ON training_job (worker_id, lease_until) WHERE status IN ('claimed','preparing','running','uploading','cancelling');
