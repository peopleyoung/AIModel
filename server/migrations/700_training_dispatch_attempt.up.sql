ALTER TABLE asset_training_run ADD COLUMN IF NOT EXISTS dispatch_attempted boolean NOT NULL DEFAULT false;
