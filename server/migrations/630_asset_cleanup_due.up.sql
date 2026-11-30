CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_cleanup_due ON asset_cleanup_intent (store_id, not_before) WHERE state <> 'complete';
