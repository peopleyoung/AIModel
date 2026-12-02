CREATE TABLE IF NOT EXISTS ontology_role_binding (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    squad_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    revision integer NOT NULL CHECK (revision > 0),
    client_token uuid NOT NULL,
    input_digest text NOT NULL,
    document jsonb NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ontology_run_binding (
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    attempt integer NOT NULL,
    dispatched_at timestamptz NOT NULL,
    document jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
