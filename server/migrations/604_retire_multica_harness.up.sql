-- Cutover requires a drained native fleet. Keep old durable records as an
-- ordinary archive until the operator exports and explicitly removes them.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_task_queue t JOIN agent_runtime r ON r.id=t.runtime_id
               WHERE r.provider='native' AND t.status IN ('running','dispatched','waiting_local_directory')) THEN
        RAISE EXCEPTION 'Drain native runs and stop old daemons before installing DeepSeek Harness';
    END IF;
    IF to_regclass('native_session') IS NOT NULL THEN
        IF EXISTS (SELECT 1 FROM native_session WHERE lease_until > now()) THEN
            RAISE EXCEPTION 'Wait for old native session leases to expire before cutover';
        END IF;
        ALTER TABLE native_session RENAME TO retired_multica_session;
    END IF;
END $$;

DROP TABLE IF EXISTS native_session;

DROP TRIGGER IF EXISTS trg_native_migration_dispatch ON agent_task_queue;
DROP FUNCTION IF EXISTS fence_native_migration_dispatch();
ALTER TABLE workspace DROP COLUMN IF EXISTS native_migration_state;
ALTER TABLE workspace DROP COLUMN IF EXISTS native_migration_receipt;

-- Old Go checkpoint ids cannot be resumed by the official JSONL backend.
UPDATE agent_task_queue t SET session_id=NULL
FROM agent_runtime r WHERE t.runtime_id=r.id AND r.provider='native';

UPDATE chat_session SET session_id=NULL WHERE runtime_id IN (SELECT id FROM agent_runtime WHERE provider='native');

-- A transport acknowledgement may have been lost. Never replay such input.
UPDATE task_supplement s SET status='failed', failure_reason='delivery_unconfirmed'
FROM agent_task_queue t JOIN agent_runtime r ON r.id=t.runtime_id
WHERE s.task_id=t.id AND r.provider='native' AND s.status='delivering';
