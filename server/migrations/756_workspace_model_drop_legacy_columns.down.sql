ALTER TABLE workspace_model ADD COLUMN IF NOT EXISTS base_url TEXT;
ALTER TABLE workspace_model ADD COLUMN IF NOT EXISTS api_key_encrypted BYTEA NOT NULL DEFAULT '';

UPDATE workspace_model m
SET base_url = c.base_url,
    api_key_encrypted = c.api_key_encrypted
FROM workspace_model_channel c
WHERE m.channel_id = c.id AND m.workspace_id = c.workspace_id;
ALTER TABLE workspace_model ALTER COLUMN base_url SET NOT NULL;
