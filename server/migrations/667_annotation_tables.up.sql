CREATE TABLE IF NOT EXISTS annotation_spec (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    project_id UUID,
    asset_id UUID NOT NULL,
    version_id UUID NOT NULL,
    spec_version TEXT NOT NULL DEFAULT 'v1',
    instructions TEXT NOT NULL DEFAULT '',
    geometry_types TEXT[] NOT NULL DEFAULT '{bbox,polygon,mask}',
    labels JSONB NOT NULL,
    allow_empty BOOLEAN NOT NULL DEFAULT true,
    revision BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS annotation_task (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    project_id UUID,
    chat_session_id UUID,
    asset_id UUID NOT NULL,
    version_id UUID NOT NULL,
    spec_id UUID NOT NULL,
    title TEXT NOT NULL,
    annotator_id UUID NOT NULL,
    reviewer_id UUID NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('proposed', 'draft', 'in_progress', 'awaiting_review', 'returned', 'approved', 'published', 'cancelled')),
    spec_snapshot JSONB NOT NULL,
    proposed_file_ids UUID[] NOT NULL DEFAULT '{}',
    total_items INT NOT NULL DEFAULT 0,
    completed_items INT NOT NULL DEFAULT 0,
    approved_items INT NOT NULL DEFAULT 0,
    output_version_id UUID,
    revision BIGINT NOT NULL DEFAULT 1,
    create_operation_id UUID,
    created_by UUID NOT NULL,
    created_by_type TEXT NOT NULL DEFAULT 'member' CHECK (created_by_type IN ('member', 'agent')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS annotation_task_item (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    task_id UUID NOT NULL,
    version_id UUID NOT NULL,
    asset_file_id UUID NOT NULL,
    ordinal INT NOT NULL,
    relative_path TEXT NOT NULL,
    image_width INT NOT NULL,
    image_height INT NOT NULL,
    status TEXT NOT NULL DEFAULT 'unannotated'
        CHECK (status IN ('unannotated', 'draft', 'submitted', 'approved', 'returned')),
    is_negative BOOLEAN NOT NULL DEFAULT false,
    marks JSONB NOT NULL DEFAULT '[]'::jsonb,
    ai_draft JSONB NOT NULL DEFAULT '[]'::jsonb,
    ai_draft_meta JSONB,
    review_note TEXT NOT NULL DEFAULT '',
    reviewed_by UUID,
    reviewed_at TIMESTAMPTZ,
    active_lock BOOLEAN NOT NULL DEFAULT true,
    revision BIGINT NOT NULL DEFAULT 1,
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS annotation_review_event (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    task_id UUID NOT NULL,
    item_id UUID,
    actor_id UUID NOT NULL,
    action TEXT NOT NULL
        CHECK (action IN ('confirm_task', 'submit', 'approve_item', 'return_item', 'approve_task', 'return_task', 'publish_version', 'cancel')),
    task_revision BIGINT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
