CREATE TABLE training_feedback_revision (
  workspace_id uuid NOT NULL,
  process_id uuid NOT NULL,
  deployment_id uuid NOT NULL,
  feedback_id uuid NOT NULL,
  revision integer NOT NULL CHECK (revision > 0),
  operation_id uuid NOT NULL,
  actor_id uuid NOT NULL,
  access_scope text NOT NULL CHECK (access_scope IN ('workspace','maintainers')),
  state text NOT NULL CHECK (state IN ('recorded','corrected','reviewed')),
  sample_sha256 text NOT NULL DEFAULT '',
  candidate_version_id uuid,
  input_digest text NOT NULL,
  content_digest text NOT NULL,
  document jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
