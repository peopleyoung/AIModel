ALTER TABLE asset_training_run
 DROP COLUMN IF EXISTS executor_state,
 DROP COLUMN IF EXISTS executor_observed_at;
