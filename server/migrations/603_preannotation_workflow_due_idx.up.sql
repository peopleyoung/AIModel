CREATE INDEX CONCURRENTLY preannotation_workflow_due_idx ON preannotation_workflow(next_attempt_at,updated_at) WHERE enabled AND status IN ('annotating','validating','importing','verifying');
