CREATE TABLE logs_transfer_gate(singleton boolean PRIMARY KEY CHECK(singleton), paused boolean NOT NULL, retention_enabled boolean NOT NULL DEFAULT true);
INSERT INTO logs_transfer_gate VALUES(true,false);
CREATE TABLE logs_transfer_runs(run_id text PRIMARY KEY, snapshot text NOT NULL, origin uuid NOT NULL);
ALTER TABLE logs_transfer_gate ADD COLUMN installed_run text REFERENCES logs_transfer_runs;
CREATE TABLE logs_transfer_pages(run_id text REFERENCES logs_transfer_runs, relation_name text NOT NULL,
    first_key text NOT NULL, last_key text NOT NULL, rows_copied integer NOT NULL,
    checksum text NOT NULL, page bigint NOT NULL, PRIMARY KEY(run_id,relation_name,page));
-- Writers and cleanup workers must drain before the operator's UPDATE returns.
CREATE FUNCTION check_log_transfer_gate() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
SET search_path=pg_catalog,public AS $$
BEGIN
    IF (SELECT paused FROM public.logs_transfer_gate WHERE singleton FOR SHARE) THEN
        RAISE EXCEPTION 'log migration in progress' USING ERRCODE='55000';
    END IF;
    RETURN NULL;
END $$;
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['vm_logs','log_receipts','log_hosts','logs_sync'] LOOP
        EXECUTE format('CREATE TRIGGER transfer_gate BEFORE INSERT OR UPDATE OR DELETE ON %I
          FOR EACH STATEMENT WHEN (current_user = ''logs_writer'') EXECUTE FUNCTION check_log_transfer_gate()',t);
    END LOOP;
END $$;

CREATE FUNCTION logs_retention_allowed() RETURNS boolean LANGUAGE sql SECURITY DEFINER
SET search_path=pg_catalog,public AS $$
    SELECT retention_enabled AND NOT paused FROM public.logs_transfer_gate WHERE singleton FOR SHARE
$$;
REVOKE ALL ON FUNCTION logs_retention_allowed() FROM PUBLIC;
