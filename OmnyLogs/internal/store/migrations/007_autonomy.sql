-- Only the paired installer can grant a namespace. An old binary must refuse
-- this schema even if it has no knowledge of the activation record.
CREATE TABLE logs_permit (
 singleton boolean PRIMARY KEY CHECK(singleton) DEFAULT true,
 origin text NOT NULL, epoch bigint NOT NULL, transfer_epoch bigint NOT NULL,
 namespace uuid NOT NULL, policy bytea NOT NULL CHECK(octet_length(policy)=32),
 installed_run text, activation uuid NOT NULL DEFAULT gen_random_uuid()
);
REVOKE ALL ON logs_permit FROM PUBLIC, logs_reader;
CREATE TRIGGER transfer_gate BEFORE INSERT OR UPDATE OR DELETE ON logs_permit
 FOR EACH STATEMENT EXECUTE FUNCTION check_log_transfer_gate();
CREATE VIEW logs_current_permit AS
 SELECT p.activation, p.origin,p.epoch,p.transfer_epoch,replace(p.namespace::text,'-','') AS namespace
 FROM logs_permit p JOIN log_claim_scope s USING(origin,epoch,transfer_epoch)
 JOIN logs_access a ON a.singleton AND a.policy=p.policy
 JOIN logs_transfer_gate g ON g.singleton AND g.installed_run IS NOT DISTINCT FROM p.installed_run;
REVOKE ALL ON logs_current_permit FROM PUBLIC, logs_reader;

-- A reader-only process must not bypass the installed access policy.
CREATE VIEW logs_requires_authorization AS SELECT EXISTS(SELECT FROM logs_permit) AS installed;
REVOKE ALL ON logs_requires_authorization FROM PUBLIC;
GRANT SELECT ON logs_requires_authorization TO logs_reader;
