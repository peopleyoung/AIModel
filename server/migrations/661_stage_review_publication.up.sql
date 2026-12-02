CREATE TABLE IF NOT EXISTS stage_review_policy (
 workspace_id UUID NOT NULL, checkpoint TEXT NOT NULL, revision INTEGER NOT NULL,
 reviewer_ids UUID[] NOT NULL, changed_by UUID NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS stage_review (
 workspace_id UUID NOT NULL, id UUID NOT NULL, operation_id UUID NOT NULL,
 checkpoint TEXT NOT NULL, subject_type TEXT NOT NULL, subject_id UUID NOT NULL,
 action TEXT NOT NULL, content_digest TEXT NOT NULL, ontology_version TEXT NOT NULL,
 connector_versions JSONB NOT NULL, target_state TEXT NOT NULL, scope JSONB NOT NULL,
 policy_revision INTEGER NOT NULL, requested_by UUID NOT NULL,
 expires_at TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), document JSONB NOT NULL
);
CREATE TABLE IF NOT EXISTS stage_review_event (
 workspace_id UUID NOT NULL, review_id UUID NOT NULL, sequence INTEGER NOT NULL,
 operation_id UUID NOT NULL, actor_id UUID NOT NULL, origin TEXT NOT NULL,
 state TEXT NOT NULL, reason TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ontology_publication (
 workspace_id UUID NOT NULL, extraction_id UUID NOT NULL, version INTEGER NOT NULL,
 review_id UUID NOT NULL, candidate_digest TEXT NOT NULL, document JSONB NOT NULL,
 published_by UUID NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
