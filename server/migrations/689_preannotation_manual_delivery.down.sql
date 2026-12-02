UPDATE preannotation_workflow SET status='paused' WHERE status='awaiting_manual_delivery';
ALTER TABLE preannotation_workflow DROP CONSTRAINT IF EXISTS preannotation_workflow_status_check;
ALTER TABLE preannotation_workflow ADD CONSTRAINT preannotation_workflow_status_check
 CHECK (status IN ('inventory', 'annotating', 'validating', 'importing', 'verifying', 'ready_for_human_review', 'paused', 'failed', 'cancelled'));
