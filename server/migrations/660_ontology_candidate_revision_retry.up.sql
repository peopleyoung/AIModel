CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ontology_candidate_revision_retry ON ontology_candidate_revision (workspace_id, extraction_id, client_token);
