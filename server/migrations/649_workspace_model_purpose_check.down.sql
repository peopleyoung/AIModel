DELETE FROM workspace_model WHERE purpose = 'embedding';
ALTER TABLE workspace_model DROP CONSTRAINT workspace_model_purpose_check;
