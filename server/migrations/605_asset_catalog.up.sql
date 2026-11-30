CREATE TABLE asset (
 id UUID NOT NULL, workspace_id UUID NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('dataset','model')),
 name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', project_id UUID, owner_id UUID NOT NULL,
 tags TEXT[] NOT NULL DEFAULT '{}', archived_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE asset_version (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL, label TEXT NOT NULL,
 revision BIGINT NOT NULL DEFAULT 1, publication_status TEXT NOT NULL DEFAULT 'draft' CHECK (publication_status IN ('draft','published')),
 verification_status TEXT NOT NULL DEFAULT 'pending' CHECK (verification_status IN ('pending','verified','failed')),
 review_status TEXT NOT NULL DEFAULT 'unknown' CHECK (review_status IN ('unknown','pending','approved','rejected')),
 metadata JSONB NOT NULL DEFAULT '{}', source_summary TEXT NOT NULL, manifest_digest TEXT, verified_at TIMESTAMPTZ,
 created_by UUID NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), published_at TIMESTAMPTZ
);
CREATE TABLE asset_file (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL, version_id UUID NOT NULL,
 relative_path TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'data', size_bytes BIGINT CHECK (size_bytes >= 0),
 sha256 TEXT, content_type TEXT NOT NULL DEFAULT '', verification_status TEXT NOT NULL DEFAULT 'pending'
);
CREATE TABLE asset_location (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL, version_id UUID NOT NULL,
 kind TEXT NOT NULL CHECK (kind IN ('external','issue','preannotation','project_resource')),
 reference_id UUID, node TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
 availability TEXT NOT NULL DEFAULT 'unknown', checked_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE asset_relation (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL, version_id UUID NOT NULL,
 source_version_id UUID NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('derived_from','fine_tuned_from','converted_from')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE asset_audit (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL, version_id UUID,
 actor_id UUID NOT NULL, action TEXT NOT NULL, revision BIGINT, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
