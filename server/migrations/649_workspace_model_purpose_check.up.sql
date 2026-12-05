ALTER TABLE workspace_model ADD CONSTRAINT workspace_model_purpose_check CHECK (purpose IN ('chat', 'embedding'));
