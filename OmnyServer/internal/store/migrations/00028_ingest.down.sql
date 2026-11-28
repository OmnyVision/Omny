ALTER TABLE vm_logs DROP COLUMN sample_id;
ALTER TABLE history_log DROP COLUMN sample_id;
ALTER TABLE history_text DROP COLUMN sample_id;
ALTER TABLE history_str DROP COLUMN sample_id;
ALTER TABLE history_uint DROP COLUMN sample_id;
ALTER TABLE history DROP COLUMN sample_id;
DROP TABLE ingest_jobs;
DROP TABLE ingest_receipts;
