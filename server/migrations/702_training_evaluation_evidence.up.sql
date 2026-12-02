CREATE TABLE IF NOT EXISTS training_evaluation_evidence (
 workspace_id uuid NOT NULL, run_id uuid NOT NULL, id uuid NOT NULL,
 request_digest text NOT NULL, recorded_by uuid NOT NULL, document jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
