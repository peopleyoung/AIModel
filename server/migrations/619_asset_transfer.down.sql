-- Only for an empty/unreleased installation. Production rollback preserves
-- transfer ledgers and cleanup intents until all external bytes are reconciled.
DROP TABLE IF EXISTS asset_cleanup_intent;
DROP TABLE IF EXISTS asset_object_receipt;
DROP TABLE IF EXISTS asset_upload_part;
DROP TABLE IF EXISTS asset_upload_session;
