CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS training_artifact_upload_part_lookup_idx
    ON training_artifact_upload_part (upload_id, part_number);
