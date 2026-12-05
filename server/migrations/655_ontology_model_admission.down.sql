DELETE FROM model_call WHERE purpose = 'ontology_embedding';
ALTER TABLE model_call DROP CONSTRAINT model_call_purpose_check,
ADD CONSTRAINT model_call_purpose_check CHECK (purpose IN
    ('execution', 'summary', 'title', 'quick_actions', 'connection_test'));
