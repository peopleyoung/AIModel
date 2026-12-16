CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS annotation_task_op_idx ON annotation_task (workspace_id, create_operation_id) WHERE create_operation_id IS NOT NULL;
