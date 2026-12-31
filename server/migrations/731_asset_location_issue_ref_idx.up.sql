CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_location_issue_ref
    ON asset_location (workspace_id, reference_id, asset_id)
    WHERE kind = 'issue' AND reference_id IS NOT NULL;
