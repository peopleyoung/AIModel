CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_receipt_object_unique ON asset_object_receipt (store_id, object_key);
