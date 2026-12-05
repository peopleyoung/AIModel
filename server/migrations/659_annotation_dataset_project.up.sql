CREATE INDEX CONCURRENTLY IF NOT EXISTS annotation_dataset_project_idx ON annotation_dataset (workspace_id, project_id, version_id);
