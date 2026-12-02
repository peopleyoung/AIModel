CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ontology_publication_identity ON ontology_publication (workspace_id, extraction_id, version);
