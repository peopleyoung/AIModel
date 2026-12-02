CREATE TABLE training_release_pause (
  workspace_id uuid NOT NULL,
  id uuid NOT NULL,
  deployment_id uuid NOT NULL,
  target_environment text NOT NULL,
  target_service text NOT NULL,
  paused_by uuid,
  source text NOT NULL CHECK (source IN ('manual', 'monitoring')),
  reason text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  resumed_at timestamptz
);
