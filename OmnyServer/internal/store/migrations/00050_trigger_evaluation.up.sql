ALTER TABLE trigger_schedule
    ADD COLUMN evaluated_clock bigint,
    ADD COLUMN evaluated_ns integer NOT NULL DEFAULT 0 CHECK (evaluated_ns BETWEEN 0 AND 999999999);

-- A changed expression starts a new timeline. The existing AFTER trigger
-- recreates the initial deadline for an enabled, non-template rule.
CREATE FUNCTION reset_trigger_evaluation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM trigger_schedule WHERE triggerid=OLD.triggerid;
    RETURN NEW;
END $$;
CREATE TRIGGER reset_trigger_evaluation BEFORE UPDATE OF expression ON triggers
FOR EACH ROW WHEN (OLD.expression IS DISTINCT FROM NEW.expression)
EXECUTE FUNCTION reset_trigger_evaluation();
