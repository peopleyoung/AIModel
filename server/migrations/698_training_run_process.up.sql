ALTER TABLE asset_training_run
 ADD COLUMN IF NOT EXISTS process_id uuid,
 ADD COLUMN IF NOT EXISTS plan_digest text,
 ADD COLUMN IF NOT EXISTS process_context jsonb;
