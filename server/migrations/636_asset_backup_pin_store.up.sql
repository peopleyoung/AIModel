CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_backup_pin_store ON asset_backup_pin (store_id, lease_until);
