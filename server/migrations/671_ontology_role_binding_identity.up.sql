CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ontology_role_binding_identity ON ontology_role_binding (workspace_id, squad_id, agent_id, revision);
