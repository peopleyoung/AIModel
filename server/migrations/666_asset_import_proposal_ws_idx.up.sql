CREATE INDEX CONCURRENTLY IF NOT EXISTS asset_import_proposal_ws_idx ON asset_import_proposal (workspace_id, status, created_at DESC);
