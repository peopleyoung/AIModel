-- Training identity and authorization are independent of agent task identity,
-- catalog publication, byte verification and upstream annotation review.
CREATE TABLE asset_training_approval (
 id UUID NOT NULL, workspace_id UUID NOT NULL, version_id UUID NOT NULL,
 manifest_digest TEXT NOT NULL CHECK (manifest_digest ~ '^[a-f0-9]{64}$'),
 actor_id UUID NOT NULL, rationale TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(), revoked_at TIMESTAMPTZ
);
CREATE TABLE asset_training_run (
 id UUID NOT NULL, workspace_id UUID NOT NULL, actor_id UUID NOT NULL,
 client_token UUID NOT NULL, runner_id TEXT NOT NULL,
 spec JSONB NOT NULL, spec_digest TEXT NOT NULL,
 inputs JSONB NOT NULL,
 state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','preparing','running','collecting','cancelling','succeeded','failed','cancelled')),
 job_id TEXT NOT NULL DEFAULT '',
 output_asset_id UUID NOT NULL, output_version_id UUID NOT NULL,
 output_declaration JSONB, result JSONB,
 cancel_reason TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '',
 lease_token UUID, lease_until TIMESTAMPTZ, poll_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), finished_at TIMESTAMPTZ
);
CREATE TABLE asset_evaluation (
 id UUID NOT NULL, workspace_id UUID NOT NULL, training_run_id UUID NOT NULL,
 model_version_id UUID NOT NULL, dataset_version_id UUID NOT NULL,
 dataset_manifest TEXT NOT NULL, split TEXT NOT NULL,
 protocol TEXT NOT NULL, code_sha256 TEXT NOT NULL, environment_sha256 TEXT NOT NULL,
 device TEXT NOT NULL, metrics JSONB NOT NULL,
 context_digest TEXT NOT NULL, source TEXT NOT NULL DEFAULT 'executor_reported',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
