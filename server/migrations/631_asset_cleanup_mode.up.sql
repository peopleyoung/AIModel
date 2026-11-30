ALTER TABLE asset_cleanup_intent ADD COLUMN IF NOT EXISTS mode TEXT NOT NULL DEFAULT 'object' CHECK (mode IN ('staging','object'));
