ALTER TABLE asset_training_run
 ADD COLUMN IF NOT EXISTS executor_state text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS executor_observed_at timestamptz;
