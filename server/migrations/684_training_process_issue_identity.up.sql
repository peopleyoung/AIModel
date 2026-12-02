CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_process_issue_identity ON training_process_issue (workspace_id,issue_id);
