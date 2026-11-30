-- Restores archive naming only. Cleared pointers and uncertain input are not
-- reconstructable; restoring the old runtime requires an exported snapshot.
DO $$ BEGIN
    IF to_regclass('native_session') IS NULL AND to_regclass('retired_multica_session') IS NOT NULL THEN
        ALTER TABLE retired_multica_session RENAME TO native_session;
    END IF;
END $$;
ALTER TABLE workspace ADD COLUMN IF NOT EXISTS native_migration_state TEXT NOT NULL DEFAULT 'none';
ALTER TABLE workspace ADD COLUMN IF NOT EXISTS native_migration_receipt JSONB NOT NULL DEFAULT '{}';
