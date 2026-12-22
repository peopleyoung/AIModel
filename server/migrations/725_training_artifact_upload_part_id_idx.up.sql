CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_part_id_idx
    ON training_artifact_upload_part (id);
