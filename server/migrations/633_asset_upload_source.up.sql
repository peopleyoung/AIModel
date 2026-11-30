-- Source identity is server-attested and is never accepted by reserve/part APIs.
ALTER TABLE asset_upload_session
 ADD COLUMN source_kind TEXT NOT NULL DEFAULT '' CHECK (source_kind IN ('','attachment')),
 ADD COLUMN source_reference_id UUID,
 ADD CONSTRAINT asset_upload_source_identity CHECK ((source_kind='' AND source_reference_id IS NULL) OR (source_kind='attachment' AND source_reference_id IS NOT NULL));
