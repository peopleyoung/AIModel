LOCK TABLE workspace_model IN ACCESS EXCLUSIVE MODE;

WITH endpoints AS (
    SELECT workspace_id, base_url, api_key_encrypted, min(created_at) AS created_at
    FROM workspace_model WHERE channel_id IS NULL
    GROUP BY workspace_id, base_url, api_key_encrypted
), inserted AS (
    INSERT INTO workspace_model_channel (id, workspace_id, name, base_url, api_key_encrypted, created_at)
    SELECT gen_random_uuid(), workspace_id,
           'Migrated Channel ' || row_number() OVER (PARTITION BY workspace_id ORDER BY created_at, base_url, api_key_encrypted),
           base_url, api_key_encrypted, created_at
    FROM endpoints
    RETURNING id, workspace_id, base_url, api_key_encrypted
)
UPDATE workspace_model m SET channel_id = c.id
FROM inserted c
WHERE m.channel_id IS NULL AND m.workspace_id = c.workspace_id
  AND m.base_url = c.base_url AND m.api_key_encrypted = c.api_key_encrypted;

ALTER TABLE workspace_model ALTER COLUMN channel_id SET NOT NULL;
