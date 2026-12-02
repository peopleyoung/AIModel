CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ontology_behavior_operation_identity ON ontology_behavior_operation (workspace_id, task_id, attempt, dispatched_at, operation_id);
