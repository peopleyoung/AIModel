ALTER TABLE model_call DROP CONSTRAINT model_call_purpose_check,
ADD CONSTRAINT model_call_purpose_check CHECK (purpose IN
    ('execution', 'summary', 'title', 'quick_actions', 'connection_test', 'ontology_embedding'));
