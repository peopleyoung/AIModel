ALTER TABLE asset_training_approval
 DROP COLUMN IF EXISTS process_id,
 DROP COLUMN IF EXISTS scope_digest,
 DROP COLUMN IF EXISTS scope_document,
 DROP COLUMN IF EXISTS authorize_operation_id,
 DROP COLUMN IF EXISTS revoke_operation_id,
 DROP COLUMN IF EXISTS revoked_by,
 DROP COLUMN IF EXISTS revocation_reason;
