ALTER TABLE asset_upload_session DROP CONSTRAINT IF EXISTS asset_upload_source_identity;
ALTER TABLE asset_upload_session DROP COLUMN IF EXISTS source_kind, DROP COLUMN IF EXISTS source_reference_id;
