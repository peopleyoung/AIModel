-- Annotation publish links a new version's receipts to the source version's
-- existing objects, so after 679 several receipts may share one
-- (store_id, object_key). This rollback fails on such data and needs manual
-- reconciliation before the unique index can be rebuilt.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS asset_receipt_object_unique ON asset_object_receipt (store_id, object_key);
