CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ontology_extraction_retry ON ontology_extraction (workspace_id, created_by, client_token);
