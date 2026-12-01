CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_ontology_source_material_revision_number
    ON ontology_source_material_revision(workspace_id, material_id, revision);
