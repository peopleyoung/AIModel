CREATE TABLE training_monitor_signal (
  workspace_id uuid NOT NULL,
  deployment_id uuid NOT NULL,
  signal_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('health','resources','drift','quality')),
  observed_at timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  document jsonb NOT NULL
);
