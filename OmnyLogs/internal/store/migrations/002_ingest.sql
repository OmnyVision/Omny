ALTER TABLE log_hosts ADD COLUMN revision bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX vm_logs_sample_id ON vm_logs(sample_id) WHERE sample_id IS NOT NULL;
CREATE INDEX vm_logs_cleanup ON vm_logs(clock);
CREATE TABLE log_receipts (
    sample_id text PRIMARY KEY, payload_hash bytea NOT NULL,
    source_address jsonb NOT NULL, value_type integer NOT NULL CHECK(value_type=-1),
    committed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE logs_sync (singleton boolean PRIMARY KEY CHECK(singleton), revision bigint NOT NULL);
INSERT INTO logs_sync VALUES(true,0);
