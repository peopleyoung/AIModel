CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_import_proposal_result_asset
    ON asset_import_proposal (workspace_id, result_asset_id, updated_at DESC)
    WHERE result_asset_id IS NOT NULL;
