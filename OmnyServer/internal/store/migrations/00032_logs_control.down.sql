DROP TRIGGER logs_host_change ON hosts;
DROP FUNCTION record_logs_host();
DROP TABLE logs_host_events, logs_catalog_version;
DROP TRIGGER ingest_owner ON ingest_receipts;
DROP FUNCTION enforce_sample_owner();
DROP TABLE sample_owners;
