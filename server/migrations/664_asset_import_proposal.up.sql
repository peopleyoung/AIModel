CREATE TABLE IF NOT EXISTS asset_import_proposal (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    project_id UUID,
    chat_session_id UUID,
    issue_id UUID,
    attachment_id UUID NOT NULL,
    target_asset_id UUID,
    suggested_name TEXT NOT NULL,
    suggested_version_label TEXT NOT NULL DEFAULT 'v1',
    source_summary TEXT NOT NULL DEFAULT '',
    auto_publish BOOLEAN NOT NULL DEFAULT false,
    preview_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'confirmed', 'dismissed', 'expired')),
    result_asset_id UUID,
    result_version_id UUID,
    created_by UUID NOT NULL,
    created_by_type TEXT NOT NULL DEFAULT 'agent' CHECK (created_by_type IN ('member', 'agent')),
    confirmed_by UUID,
    confirmed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
