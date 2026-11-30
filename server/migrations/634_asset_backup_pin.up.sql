-- Global operator-owned storage leases; not owned by a workspace. A live pin
-- blocks new object cleanup claims while a consistent DB/object backup runs.
CREATE TABLE asset_backup_pin (
 id UUID NOT NULL, store_id TEXT NOT NULL,
 lease_until TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
