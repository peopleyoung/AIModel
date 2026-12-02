CREATE TABLE training_deployment (
  workspace_id uuid NOT NULL,
  process_id uuid NOT NULL,
  id uuid NOT NULL,
  operation_id uuid NOT NULL,
  review_id uuid NOT NULL,
  target_environment text NOT NULL,
  target_service text NOT NULL,
  initiated_by uuid NOT NULL,
  request_digest text NOT NULL,
  state text NOT NULL CHECK (state IN ('dispatching', 'accepted', 'deploying', 'unknown', 'unhealthy', 'ready', 'failed', 'blocked')),
  document jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
