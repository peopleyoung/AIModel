ALTER TABLE training_release_pause ADD COLUMN resumed_by uuid, ADD COLUMN resume_operation_id uuid, ADD COLUMN resume_reason text;
