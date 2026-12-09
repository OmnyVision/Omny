ALTER TABLE logs_route ADD COLUMN hold_host_deletes boolean NOT NULL DEFAULT false;
ALTER TABLE logs_route ADD COLUMN installation_id uuid NOT NULL DEFAULT gen_random_uuid();
CREATE FUNCTION guard_log_host_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (SELECT hold_host_deletes FROM logs_route WHERE singleton FOR SHARE) THEN
        RAISE EXCEPTION 'host deletion paused for log migration' USING ERRCODE='55000';
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER guard_log_host_delete BEFORE DELETE ON hosts
    FOR EACH STATEMENT EXECUTE FUNCTION guard_log_host_delete();
