CREATE TABLE ontology_source_material (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    latest_revision INTEGER NOT NULL DEFAULT 0 CHECK (latest_revision >= 0),
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE ontology_source_material_revision (
    id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    material_id UUID NOT NULL,
    revision INTEGER NOT NULL CHECK (revision > 0),
    name TEXT NOT NULL,
    material_type TEXT NOT NULL CHECK (material_type IN ('procedure', 'policy', 'api_contract', 'database_schema', 'code', 'sample', 'other')),
    original_source TEXT NOT NULL,
    source_version TEXT NOT NULL DEFAULT '',
    code_nature TEXT NOT NULL CHECK (code_nature IN ('current', 'historical', 'not_code')),
    access_scope TEXT NOT NULL CHECK (access_scope IN ('workspace', 'maintainers')),
    content TEXT NOT NULL CHECK (octet_length(content) <= 1048576),
    sha256 TEXT NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
