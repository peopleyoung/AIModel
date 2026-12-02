ALTER TABLE training_process_task ADD COLUMN IF NOT EXISTS input_digest text NOT NULL DEFAULT '';
