-- A fresh install has no journal. Upgrading an existing journal requires a
-- verified external copy and an explicit acknowledgement bound to this installation.
LOCK TABLE vm_logs, ingest_receipts IN SHARE ROW EXCLUSIVE MODE;
DO $$
BEGIN
    IF (EXISTS (SELECT FROM vm_logs) OR EXISTS (SELECT FROM ingest_receipts WHERE value_type = -1))
       AND NOT EXISTS (
           SELECT FROM logs_route WHERE singleton AND mode = 'forward'
           AND installation_id::text = current_setting('omny.verified_logs_origin', true)
       ) THEN
        RAISE EXCEPTION 'verify OmnyLogs transfer and final backup before retiring legacy VM logs';
    END IF;
END $$;
DROP TABLE vm_logs;
DROP FUNCTION check_local_log_write();
DELETE FROM ingest_receipts WHERE value_type = -1;
ALTER TABLE ingest_receipts ADD CONSTRAINT metric_receipts_only CHECK (value_type <> -1);
