CREATE TABLE IF NOT EXISTS training_process_handoff (
 workspace_id uuid NOT NULL, process_id uuid NOT NULL, id uuid NOT NULL,
 task_id uuid NOT NULL, requested_by uuid NOT NULL, recipient_user_id uuid NOT NULL,
 operation_id uuid NOT NULL, request_digest text NOT NULL, document jsonb NOT NULL,
 state text NOT NULL DEFAULT 'offered' CHECK (state IN ('offered','claimed','returned','rejected')),
 created_at timestamptz NOT NULL DEFAULT now(),
 resolved_at timestamptz, resolved_by uuid, resolution_operation_id uuid, resolution_reason text NOT NULL DEFAULT '',
 claim_attempt integer, claim_dispatched_at timestamptz
);
