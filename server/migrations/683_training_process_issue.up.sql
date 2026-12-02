CREATE TABLE IF NOT EXISTS training_process_issue (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, process_id uuid NOT NULL,
 linked_by uuid NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
