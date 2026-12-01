CREATE INDEX CONCURRENTLY IF NOT EXISTS ontology_extraction_queue ON ontology_extraction (updated_at) WHERE operation <> '';
