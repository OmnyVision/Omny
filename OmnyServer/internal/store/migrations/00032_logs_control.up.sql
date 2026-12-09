-- Serialize installation with old writers and catalogue changes.
LOCK TABLE ingest_receipts, hosts IN SHARE ROW EXCLUSIVE MODE;
CREATE TABLE sample_owners (sample_id text PRIMARY KEY, kind text NOT NULL CHECK (kind IN ('metric','vm_log')));
INSERT INTO sample_owners SELECT sample_id, CASE WHEN value_type=-1 THEN 'vm_log' ELSE 'metric' END FROM ingest_receipts;

CREATE FUNCTION enforce_sample_owner() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE k text := CASE WHEN NEW.value_type=-1 THEN 'vm_log' ELSE 'metric' END;
BEGIN
    INSERT INTO sample_owners VALUES (NEW.sample_id,k) ON CONFLICT DO NOTHING;
    IF NOT EXISTS(SELECT FROM sample_owners WHERE sample_id=NEW.sample_id AND kind=k) THEN
        RAISE EXCEPTION 'sample_id_conflict' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER ingest_owner BEFORE INSERT ON ingest_receipts FOR EACH ROW EXECUTE FUNCTION enforce_sample_owner();

CREATE TABLE logs_catalog_version (singleton boolean PRIMARY KEY CHECK(singleton), revision bigint NOT NULL);
CREATE TABLE logs_host_events (revision bigint PRIMARY KEY, hostid bigint NOT NULL, name text NOT NULL, deleted boolean NOT NULL);
CREATE INDEX logs_host_latest ON logs_host_events(hostid, revision DESC);
INSERT INTO logs_host_events SELECT row_number() OVER (ORDER BY hostid),hostid,name,false FROM hosts;
INSERT INTO logs_catalog_version SELECT true,coalesce(max(revision),0) FROM logs_host_events;
CREATE FUNCTION record_logs_host() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE rev bigint;
BEGIN
    IF TG_OP='UPDATE' AND OLD.name=NEW.name THEN RETURN NEW; END IF;
    UPDATE logs_catalog_version SET revision=revision+1 RETURNING revision INTO rev;
    IF TG_OP='DELETE' THEN
        INSERT INTO logs_host_events VALUES(rev,OLD.hostid,OLD.name,true);
        RETURN OLD;
    END IF;
    INSERT INTO logs_host_events VALUES(rev,NEW.hostid,NEW.name,false);
    RETURN NEW;
END $$;
CREATE TRIGGER logs_host_change AFTER INSERT OR UPDATE OF name OR DELETE ON hosts
FOR EACH ROW EXECUTE FUNCTION record_logs_host();
