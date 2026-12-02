CREATE TABLE training_iteration (
 workspace_id uuid NOT NULL, process_id uuid NOT NULL, id uuid NOT NULL,
 requested_by uuid NOT NULL, operation_id uuid NOT NULL, request_digest text NOT NULL,
 proposal_digest text NOT NULL, document jsonb NOT NULL,
 successor_id uuid, confirmation_operation_id uuid, confirmed_by uuid, confirmed_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now()
);
