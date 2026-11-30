-- Upload intent is committed before touching external storage. No foreign keys:
-- cleanup intents must survive workspace removal and database/object failures.
CREATE TABLE asset_upload_session (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL,
 version_id UUID NOT NULL, file_id UUID NOT NULL, actor_id UUID NOT NULL,
 client_token UUID NOT NULL, revision BIGINT NOT NULL CHECK (revision > 0),
 store_id TEXT NOT NULL, object_key TEXT NOT NULL, backend_upload_id TEXT NOT NULL DEFAULT '',
 expected_size BIGINT NOT NULL CHECK (expected_size >= 0),
 expected_sha256 TEXT NOT NULL CHECK (expected_sha256 ~ '^[a-f0-9]{64}$'),
 part_size BIGINT NOT NULL CHECK (part_size BETWEEN 5242880 AND 67108864),
 part_count INTEGER NOT NULL CHECK (part_count BETWEEN 1 AND 10000),
 state TEXT NOT NULL DEFAULT 'initializing' CHECK (state IN ('initializing','uploading','sealing','complete','cancelled','expired')),
 lease_token UUID, lease_until TIMESTAMPTZ,
 expires_at TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), completed_at TIMESTAMPTZ, cleaned_at TIMESTAMPTZ
);
CREATE TABLE asset_upload_part (
 workspace_id UUID NOT NULL, upload_id UUID NOT NULL,
 part_number INTEGER NOT NULL CHECK (part_number BETWEEN 1 AND 10000),
 size_bytes BIGINT NOT NULL CHECK (size_bytes BETWEEN 0 AND 67108864),
 sha256 TEXT NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'), etag TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL CHECK (state IN ('writing','complete')),
 lease_token UUID, lease_until TIMESTAMPTZ, updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE asset_object_receipt (
 id UUID NOT NULL, workspace_id UUID NOT NULL, asset_id UUID NOT NULL,
 version_id UUID NOT NULL, file_id UUID NOT NULL,
 store_id TEXT NOT NULL, object_key TEXT NOT NULL,
 size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
 sha256 TEXT NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
 verified_at TIMESTAMPTZ NOT NULL DEFAULT now(), detached_at TIMESTAMPTZ, deleted_at TIMESTAMPTZ
);
CREATE TABLE asset_cleanup_intent (
 id UUID NOT NULL, workspace_id UUID NOT NULL,
 store_id TEXT NOT NULL, object_key TEXT NOT NULL, backend_upload_id TEXT NOT NULL DEFAULT '',
 not_before TIMESTAMPTZ NOT NULL,
 state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','deleting','complete')),
 lease_token UUID, lease_until TIMESTAMPTZ,
 attempts INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), completed_at TIMESTAMPTZ
);
