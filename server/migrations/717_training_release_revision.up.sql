CREATE TABLE training_release_revision (
  workspace_id uuid NOT NULL,
  process_id uuid NOT NULL,
  revision integer NOT NULL CHECK (revision > 0),
  id uuid NOT NULL,
  operation_id uuid NOT NULL,
  input_digest text NOT NULL,
  changed_by uuid NOT NULL,
  document jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
