-- A claim binds a type only. Neither the payload nor source authorization
-- belongs in this queue. A changed transfer or authority invalidates leases.
CREATE VIEW log_claim_scope AS
SELECT origin, epoch, transfer_epoch
FROM logs_access CROSS JOIN logs_access_source
WHERE singleton AND NOT paused AND observed_transfer=transfer_epoch
  AND origin IS NOT NULL AND (expected_origin IS NULL OR expected_origin=origin);

CREATE TABLE log_claims (
    sample_id text PRIMARY KEY CHECK (octet_length(sample_id) BETWEEN 1 AND 128),
    origin text NOT NULL, epoch bigint NOT NULL, transfer_epoch bigint NOT NULL,
    conflict boolean, attempts integer NOT NULL DEFAULT 0,
    due timestamptz NOT NULL DEFAULT now(), lease uuid,
    expires timestamptz NOT NULL DEFAULT now()+interval '24 hours'
);
CREATE INDEX log_claim_due ON log_claims(due) WHERE conflict IS NULL;
CREATE INDEX log_claim_expiry ON log_claims(expires);
REVOKE ALL ON log_claims, log_claim_scope FROM PUBLIC, logs_reader;
CREATE TRIGGER transfer_gate BEFORE INSERT OR UPDATE OR DELETE ON log_claims
    FOR EACH STATEMENT EXECUTE FUNCTION check_log_transfer_gate();
