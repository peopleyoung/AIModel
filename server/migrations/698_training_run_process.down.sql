ALTER TABLE asset_training_run
 DROP COLUMN IF EXISTS process_id,
 DROP COLUMN IF EXISTS plan_digest,
 DROP COLUMN IF EXISTS process_context;
