CREATE INDEX CONCURRENTLY IF NOT EXISTS training_cancel_proposal_job_state_idx
    ON training_cancel_proposal (workspace_id, job_id, status);
