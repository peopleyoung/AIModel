CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_job_path_idx
    ON training_artifact_upload (workspace_id, job_id, relative_path) WHERE state NOT IN ('cancelled','expired');
