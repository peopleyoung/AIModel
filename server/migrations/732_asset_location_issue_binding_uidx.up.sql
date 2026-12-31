CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uidx_asset_location_issue_binding
    ON asset_location (workspace_id, asset_id, version_id, reference_id, description)
    WHERE kind = 'issue' AND reference_id IS NOT NULL AND (description LIKE 'input:%' OR description LIKE 'output:%');
