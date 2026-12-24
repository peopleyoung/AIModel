CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_import_proposal_issue
    ON asset_import_proposal (workspace_id, issue_id, updated_at DESC)
    WHERE issue_id IS NOT NULL;
