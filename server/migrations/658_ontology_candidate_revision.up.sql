CREATE TABLE IF NOT EXISTS ontology_candidate_revision (
    workspace_id UUID NOT NULL,
    extraction_id UUID NOT NULL,
    revision INTEGER NOT NULL,
    client_token UUID NOT NULL,
    created_by UUID NOT NULL,
    reason TEXT NOT NULL,
    digest TEXT NOT NULL,
    document JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
