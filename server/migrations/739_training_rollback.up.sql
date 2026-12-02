CREATE TABLE training_rollback (
  workspace_id uuid NOT NULL,
  process_id uuid NOT NULL,
  deployment_id uuid NOT NULL,
  pause_id uuid NOT NULL,
  id uuid NOT NULL,
  operation_id uuid,
  target_environment text NOT NULL,
  target_service text NOT NULL,
  state text NOT NULL CHECK (state IN ('proposed','dispatching','accepted','recovering','partial','unknown','failed','verified','blocked')),
  verified_at timestamptz,
  document jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
