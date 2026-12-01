CREATE TABLE ontology_extraction (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    created_by UUID NOT NULL,
    task_id UUID,
    client_token UUID NOT NULL,
    input_digest TEXT NOT NULL,
    sources JSONB NOT NULL,
    state TEXT NOT NULL,
    document JSONB NOT NULL,
    operation TEXT NOT NULL DEFAULT '',
    operation_id UUID NOT NULL,
    lease_until TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
