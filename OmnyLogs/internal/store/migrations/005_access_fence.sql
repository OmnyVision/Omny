-- Keep the transfer boundary on the gate itself. The operator never has to
-- acquire the snapshot row while holding the gate lock.
ALTER TABLE logs_transfer_gate ADD COLUMN transfer_epoch bigint NOT NULL DEFAULT 0;
CREATE FUNCTION advance_transfer_epoch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.transfer_epoch := OLD.transfer_epoch + 1;
    RETURN NEW;
END $$;
CREATE TRIGGER advance_transfer_epoch BEFORE UPDATE ON logs_transfer_gate
    FOR EACH ROW WHEN (OLD.paused IS DISTINCT FROM NEW.paused
                    OR OLD.installed_run IS DISTINCT FROM NEW.installed_run)
    EXECUTE FUNCTION advance_transfer_epoch();

-- NULL origin means a fresh installation. An incomplete transfer has no row.
CREATE VIEW logs_access_source AS
SELECT g.transfer_epoch, g.paused, r.origin::text AS expected_origin
FROM logs_transfer_gate g LEFT JOIN logs_transfer_runs r ON r.run_id=g.installed_run
WHERE g.singleton AND (r.origin IS NOT NULL OR
    (g.installed_run IS NULL AND NOT EXISTS (SELECT FROM logs_transfer_runs)));
REVOKE ALL ON logs_access_source FROM PUBLIC, logs_reader;

ALTER TABLE logs_access
    ADD COLUMN observed_transfer bigint,
    ADD COLUMN invalid_through bigint NOT NULL DEFAULT 0;
-- Preserve the last complete image and every previous high-water mark.
UPDATE logs_access SET invalid_through=high;
