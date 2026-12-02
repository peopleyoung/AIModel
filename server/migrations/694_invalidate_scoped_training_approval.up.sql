CREATE OR REPLACE FUNCTION invalidate_scoped_training_approvals_for_member()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF OLD.role IN ('admin', 'owner') THEN
  IF TG_OP = 'DELETE' THEN
   UPDATE asset_training_approval
   SET revoked_at=now(),revocation_reason='authority_lost'
   WHERE workspace_id=OLD.workspace_id AND actor_id=OLD.user_id
      AND process_id IS NOT NULL AND revoked_at IS NULL;
  ELSIF NEW.role NOT IN ('admin', 'owner') THEN
   UPDATE asset_training_approval
   SET revoked_at=now(),revocation_reason='authority_lost'
   WHERE workspace_id=OLD.workspace_id AND actor_id=OLD.user_id
      AND process_id IS NOT NULL AND revoked_at IS NULL;
  END IF;
 END IF;
 RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS invalidate_scoped_training_approval_member ON member;
CREATE TRIGGER invalidate_scoped_training_approval_member
AFTER UPDATE OF role OR DELETE ON member
FOR EACH ROW EXECUTE FUNCTION invalidate_scoped_training_approvals_for_member();
