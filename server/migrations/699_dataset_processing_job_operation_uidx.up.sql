CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uidx_dataset_processing_job_operation
    ON dataset_processing_job (workspace_id, operation_id)
    WHERE operation_id IS NOT NULL AND operation_id <> '';
