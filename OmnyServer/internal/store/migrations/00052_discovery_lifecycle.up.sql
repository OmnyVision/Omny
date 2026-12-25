-- Keep user status independent of removal. Only successful materialization
-- may resume the rule, even if discovery has already recreated the item.
ALTER TABLE triggers ADD COLUMN discovery_suspended boolean NOT NULL DEFAULT false;

CREATE OR REPLACE FUNCTION schedule_trigger_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.discovery_suspended THEN
        DELETE FROM functions WHERE triggerid=NEW.triggerid;
    END IF;
    IF NEW.status=0 AND NEW.templateid IS NULL AND NOT NEW.discovery_suspended THEN
        INSERT INTO trigger_schedule(triggerid,due_clock) VALUES(NEW.triggerid,0)
        ON CONFLICT(triggerid) DO UPDATE SET due_clock=0,due_ns=0,failures=0,reason='';
    ELSE
        DELETE FROM trigger_schedule WHERE triggerid=NEW.triggerid;
    END IF;
    RETURN NEW;
END $$;
-- Resumption updates expression in the upsert, so trigger_change handles it.
CREATE TRIGGER trigger_suspension AFTER UPDATE OF discovery_suspended ON triggers
FOR EACH ROW WHEN (NEW.discovery_suspended AND NOT OLD.discovery_suspended)
EXECUTE FUNCTION schedule_trigger_change();

-- Updating the rule itself serializes removal with a claimed deadline.
CREATE FUNCTION suspend_discovered_triggers() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE triggers SET discovery_suspended=true WHERE discovery_objectid=NEW.id;
    RETURN NEW;
END $$;
CREATE TRIGGER discovery_removal AFTER UPDATE OF state ON discovered_objects
FOR EACH ROW WHEN (NEW.state='removed' AND OLD.state IS DISTINCT FROM NEW.state)
EXECUTE FUNCTION suspend_discovered_triggers();

UPDATE triggers t SET discovery_suspended=true
FROM discovered_objects o WHERE o.id=t.discovery_objectid AND o.state='removed';
