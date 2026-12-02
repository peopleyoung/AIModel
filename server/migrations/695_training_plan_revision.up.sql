CREATE TABLE IF NOT EXISTS training_plan_revision (
 workspace_id uuid NOT NULL, process_id uuid NOT NULL, revision integer NOT NULL,
 operation_id uuid NOT NULL, request_digest text NOT NULL, document jsonb NOT NULL,
 changed_by uuid NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
