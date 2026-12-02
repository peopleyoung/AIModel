CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ontology_run_binding_claim ON ontology_run_binding (workspace_id, task_id, attempt, dispatched_at);
