CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_location_issue_asset
    ON asset_location (workspace_id, asset_id, created_at DESC)
    WHERE kind = 'issue' AND reference_id IS NOT NULL;
