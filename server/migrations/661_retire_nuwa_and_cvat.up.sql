DROP TABLE IF EXISTS nuwa_extraction;
DROP TABLE IF EXISTS nuwa_agent_config;
DROP TABLE IF EXISTS annotation_dataset;
DROP TABLE IF EXISTS annotation_submission;
DROP TABLE IF EXISTS annotation_release_preparation;
DROP TABLE IF EXISTS annotation_task_change_request;
DROP TABLE IF EXISTS annotation_validation_report;
DROP TABLE IF EXISTS annotation_review_event;
DROP TABLE IF EXISTS annotation_task_item;
DROP TABLE IF EXISTS annotation_task;
DROP TABLE IF EXISTS annotation_spec;
DROP TABLE IF EXISTS preannotation_unit;
DROP TABLE IF EXISTS preannotation_item;
DROP TABLE IF EXISTS preannotation_workflow;

ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS ontology_binding;
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS capability_policy_snapshot JSONB;

ALTER TABLE asset_file ADD COLUMN IF NOT EXISTS media_width INT CHECK (media_width IS NULL OR media_width > 0);
ALTER TABLE asset_file ADD COLUMN IF NOT EXISTS media_height INT CHECK (media_height IS NULL OR media_height > 0);
