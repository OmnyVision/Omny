ALTER TABLE action_operations ADD COLUMN recipient_required boolean NOT NULL DEFAULT false;
ALTER TABLE alert_event_operations ADD COLUMN recipient_required boolean NOT NULL DEFAULT false;

-- For legacy recovery operations NULL cannot distinguish a direct route
-- from a deleted user. Require confirmation before permitting direct sends.
UPDATE action_operations SET recipient_required = true WHERE op_type = 'recovery';
UPDATE alert_event_operations SET recipient_required = true WHERE dedupe_key LIKE 'recovery:v2:%';

-- ON DELETE SET NULL must leave the routing decision intact.
CREATE FUNCTION require_operation_recipient() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.recipient_required := true;
    RETURN NEW;
END;
$$;

CREATE TRIGGER require_operation_recipient
BEFORE INSERT OR UPDATE OF userid, recipient_required ON action_operations
FOR EACH ROW WHEN (NEW.userid IS NOT NULL)
EXECUTE FUNCTION require_operation_recipient();
