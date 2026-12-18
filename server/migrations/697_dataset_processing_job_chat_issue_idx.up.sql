CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_dataset_processing_job_chat_issue
    ON dataset_processing_job (workspace_id, chat_session_id, issue_id, status);
