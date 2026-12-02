CREATE TABLE IF NOT EXISTS training_process (
 id uuid NOT NULL, workspace_id uuid NOT NULL, squad_id uuid NOT NULL,
 created_by uuid NOT NULL, client_token uuid NOT NULL, input_digest text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS training_process_revision (
 workspace_id uuid NOT NULL, process_id uuid NOT NULL, revision integer NOT NULL,
 operation_id uuid NOT NULL, input_digest text NOT NULL, document jsonb NOT NULL,
 changed_by uuid NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS training_process_task (
 workspace_id uuid NOT NULL, process_id uuid NOT NULL, task_id uuid NOT NULL,
 operation_id uuid NOT NULL, linked_by uuid NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
