CREATE UNIQUE INDEX CONCURRENTLY preannotation_workflow_active_issue_idx ON preannotation_workflow(workspace_id,issue_id) WHERE status NOT IN ('ready_for_human_review','failed','cancelled');
