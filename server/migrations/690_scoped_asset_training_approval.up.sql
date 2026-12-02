ALTER TABLE asset_training_approval
 ADD COLUMN IF NOT EXISTS process_id uuid,
 ADD COLUMN IF NOT EXISTS scope_digest text,
 ADD COLUMN IF NOT EXISTS scope_document jsonb,
 ADD COLUMN IF NOT EXISTS authorize_operation_id uuid,
 ADD COLUMN IF NOT EXISTS revoke_operation_id uuid,
 ADD COLUMN IF NOT EXISTS revoked_by uuid,
 ADD COLUMN IF NOT EXISTS revocation_reason text;
