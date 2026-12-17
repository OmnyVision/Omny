\getenv writer_password LOGS_WRITER_PASSWORD
BEGIN;
SELECT pg_advisory_xact_lock(684551013);
SELECT 'CREATE ROLE logs_writer LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname='logs_writer') \gexec
ALTER ROLE logs_writer PASSWORD :'writer_password';
GRANT USAGE ON SCHEMA public TO logs_writer;
GRANT SELECT ON logs_schema_version TO logs_writer;
GRANT SELECT, INSERT, UPDATE ON log_hosts TO logs_writer;
GRANT SELECT, UPDATE ON logs_sync TO logs_writer;
GRANT SELECT, INSERT ON log_receipts TO logs_writer;
GRANT SELECT, INSERT, DELETE ON vm_logs TO logs_writer;
GRANT USAGE ON SEQUENCE vm_logs_logid_seq TO logs_writer;
SELECT 'GRANT EXECUTE ON FUNCTION logs_retention_allowed() TO logs_writer'
 WHERE to_regprocedure('logs_retention_allowed()') IS NOT NULL \gexec
SELECT 'GRANT SELECT, UPDATE ON logs_access TO logs_writer'
 WHERE to_regclass('public.logs_access') IS NOT NULL \gexec
SELECT 'GRANT SELECT ON logs_access_source TO logs_writer'
 WHERE to_regclass('public.logs_access_source') IS NOT NULL \gexec
SELECT 'GRANT SELECT,INSERT,UPDATE,DELETE ON log_claims TO logs_writer'
 WHERE to_regclass('public.log_claims') IS NOT NULL \gexec
SELECT 'GRANT SELECT ON log_claim_scope TO logs_writer'
 WHERE to_regclass('public.log_claim_scope') IS NOT NULL \gexec
SELECT 'GRANT SELECT ON logs_permit, logs_current_permit TO logs_writer'
 WHERE to_regclass('public.logs_permit') IS NOT NULL \gexec
COMMIT;
