CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS annotation_task_item_ord_idx ON annotation_task_item (task_id, ordinal);
