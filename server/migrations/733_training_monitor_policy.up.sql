CREATE TABLE training_monitor_policy (
  workspace_id uuid NOT NULL,
  target_environment text NOT NULL,
  target_service text NOT NULL,
  connector_version text NOT NULL,
  target_policy_digest text NOT NULL,
  revision integer NOT NULL CHECK (revision > 0),
  configured_by uuid NOT NULL,
  rules jsonb NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
