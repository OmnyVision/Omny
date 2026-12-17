-- Drain both paths before enforcing the disjoint byte ranges. NOT VALID
-- fences new writes without removing or blessing historical collisions.
LOCK TABLE sample_owners, ingest_receipts IN ACCESS EXCLUSIVE MODE;
ALTER TABLE sample_owners ADD CONSTRAINT owner_legacy_id
    CHECK (octet_length(sample_id) BETWEEN 1 AND 128) NOT VALID;
ALTER TABLE ingest_receipts ADD CONSTRAINT receipt_legacy_id
    CHECK (octet_length(sample_id) BETWEEN 1 AND 128) NOT VALID;

CREATE FUNCTION immutable_sample_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'immutable sample ownership' USING ERRCODE='23514';
END $$;
CREATE TRIGGER owner_permanent BEFORE UPDATE OR DELETE OR TRUNCATE ON sample_owners
    FOR EACH STATEMENT EXECUTE FUNCTION immutable_sample_owner();
CREATE TRIGGER receipt_identity BEFORE UPDATE OF sample_id,value_type ON ingest_receipts
    FOR EACH ROW WHEN (OLD.sample_id IS DISTINCT FROM NEW.sample_id OR OLD.value_type IS DISTINCT FROM NEW.value_type)
    EXECUTE FUNCTION immutable_sample_owner();

ALTER TABLE logs_route ADD COLUMN ownership_generation uuid NOT NULL DEFAULT gen_random_uuid();
