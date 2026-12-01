CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ontology_source_material_workspace_created
    ON ontology_source_material(workspace_id, created_at DESC, id DESC);
