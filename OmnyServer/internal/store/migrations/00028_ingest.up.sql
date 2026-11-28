CREATE TABLE ingest_receipts (
    sample_id text PRIMARY KEY,
    payload_hash bytea NOT NULL,
    source_address jsonb NOT NULL,
    value_type integer NOT NULL,
    committed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ingest_jobs (
    job_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    itemid bigint NOT NULL,
    sample_id text UNIQUE REFERENCES ingest_receipts(sample_id),
    available_at timestamptz NOT NULL DEFAULT now(),
    attempt bigint NOT NULL DEFAULT 0
);
CREATE INDEX ingest_jobs_ready ON ingest_jobs (available_at, job_id);

ALTER TABLE history ADD COLUMN sample_id text;
ALTER TABLE history_uint ADD COLUMN sample_id text;
ALTER TABLE history_str ADD COLUMN sample_id text;
ALTER TABLE history_text ADD COLUMN sample_id text;
ALTER TABLE history_log ADD COLUMN sample_id text;
ALTER TABLE vm_logs ADD COLUMN sample_id text;
