CREATE TABLE IF NOT EXISTS ontology_behavior_operation (
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    attempt integer NOT NULL,
    dispatched_at timestamptz NOT NULL,
    operation_id uuid NOT NULL,
    request_digest text NOT NULL,
    document jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
