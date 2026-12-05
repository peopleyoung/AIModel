CREATE INDEX CONCURRENTLY IF NOT EXISTS nuwa_extraction_chat_idx ON nuwa_extraction (workspace_id, chat_session_id, created_at DESC);
