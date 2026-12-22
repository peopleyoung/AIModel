CREATE INDEX CONCURRENTLY IF NOT EXISTS training_job_project_status_idx
    ON training_job (workspace_id, project_id, status);
