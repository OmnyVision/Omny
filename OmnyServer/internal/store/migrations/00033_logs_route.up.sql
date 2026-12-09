CREATE TABLE logs_route (
    singleton boolean PRIMARY KEY CHECK (singleton),
    mode text NOT NULL CHECK (mode IN ('local','paused','forward')),
    retention_enabled boolean NOT NULL DEFAULT true
);
INSERT INTO logs_route(singleton,mode) VALUES (true, 'local');

-- Also fences transactions from receivers running the pre-adapter binary.
CREATE FUNCTION check_local_log_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (SELECT mode FROM logs_route WHERE singleton FOR SHARE) IS DISTINCT FROM 'local' THEN
        RAISE EXCEPTION 'local log writer paused';
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER check_local_log_write BEFORE INSERT ON vm_logs
    FOR EACH STATEMENT EXECUTE FUNCTION check_local_log_write();
