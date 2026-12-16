ALTER TABLE asset_file DROP COLUMN IF EXISTS media_height;
ALTER TABLE asset_file DROP COLUMN IF EXISTS media_width;
ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS capability_policy_snapshot;
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS ontology_binding JSONB;
