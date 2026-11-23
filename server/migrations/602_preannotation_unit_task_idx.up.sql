CREATE UNIQUE INDEX CONCURRENTLY preannotation_unit_task_idx ON preannotation_unit(task_id) WHERE task_id IS NOT NULL;
