CREATE TABLE trigger_schedule (
    triggerid bigint PRIMARY KEY REFERENCES triggers ON DELETE CASCADE,
    due_clock bigint,
    due_ns integer NOT NULL DEFAULT 0 CHECK (due_ns BETWEEN 0 AND 999999999),
    failures integer NOT NULL DEFAULT 0,
    reason text NOT NULL DEFAULT ''
);
CREATE INDEX trigger_due ON trigger_schedule(due_clock,due_ns,triggerid) WHERE due_clock IS NOT NULL;

-- Bound the upgrade scan. Concurrent new definitions are queued by the trigger.
CREATE TABLE trigger_backfill (
    singleton boolean PRIMARY KEY CHECK (singleton),
    cursor_id bigint NOT NULL,
    last_id bigint NOT NULL
);
CREATE FUNCTION schedule_trigger_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status=0 AND NEW.templateid IS NULL THEN
        INSERT INTO trigger_schedule(triggerid,due_clock) VALUES(NEW.triggerid,0)
        ON CONFLICT(triggerid) DO UPDATE SET due_clock=0,due_ns=0,failures=0,reason='';
    ELSE
        DELETE FROM trigger_schedule WHERE triggerid=NEW.triggerid;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER trigger_change AFTER INSERT OR UPDATE OF expression,status,templateid ON triggers
FOR EACH ROW EXECUTE FUNCTION schedule_trigger_change();
INSERT INTO trigger_backfill SELECT true,0,coalesce(max(triggerid),0) FROM triggers;

CREATE INDEX trigger_str_time ON history_str(itemid,clock DESC,ns DESC);
CREATE INDEX trigger_text_time ON history_text(itemid,clock DESC,ns DESC);
CREATE INDEX trigger_log_time ON history_log(itemid,clock DESC,ns DESC);

-- A parked rule can lose its only reverse link on deletion. Wake it before
-- the FK cascade, so the evaluator can diagnose/re-resolve the reference.
CREATE FUNCTION wake_item_rules() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE trigger_schedule SET due_clock=0,due_ns=0
    WHERE triggerid IN (SELECT triggerid FROM functions WHERE itemid=OLD.itemid);
    RETURN OLD;
END $$;
CREATE TRIGGER trigger_item_delete BEFORE DELETE ON items
FOR EACH ROW EXECUTE FUNCTION wake_item_rules();
CREATE TRIGGER trigger_item_change AFTER UPDATE OF key_,hostid,status ON items
FOR EACH ROW WHEN ((OLD.key_,OLD.hostid,OLD.status) IS DISTINCT FROM (NEW.key_,NEW.hostid,NEW.status))
EXECUTE FUNCTION wake_item_rules();

CREATE FUNCTION wake_host_rules() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE trigger_schedule SET due_clock=0,due_ns=0
    WHERE triggerid IN (SELECT f.triggerid FROM functions f JOIN items i USING(itemid)
                        WHERE i.hostid=NEW.hostid);
    RETURN NEW;
END $$;
CREATE TRIGGER trigger_host_change AFTER UPDATE OF name,status ON hosts
FOR EACH ROW WHEN ((OLD.name,OLD.status) IS DISTINCT FROM (NEW.name,NEW.status))
EXECUTE FUNCTION wake_host_rules();
