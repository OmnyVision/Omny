-- One MVCC pointer. The observed head can lead the committed image.
CREATE TABLE logs_access (
    singleton boolean PRIMARY KEY CHECK(singleton),
    origin text, high bigint NOT NULL DEFAULT 0, epoch bigint NOT NULL DEFAULT 0,
    policy bytea, barrier bytea, observed_revision bigint NOT NULL DEFAULT 0,
    generation bigint NOT NULL DEFAULT 0, revision bigint NOT NULL DEFAULT 0,
    content bytea, digest bytea, issued_ms bigint, expires_ms bigint,
    image bytea CHECK(octet_length(image)<=16777216)
);
INSERT INTO logs_access(singleton) VALUES(true);
REVOKE ALL ON logs_access FROM PUBLIC, logs_reader;
CREATE TRIGGER transfer_gate BEFORE INSERT OR UPDATE OR DELETE ON logs_access
    FOR EACH STATEMENT WHEN (current_user = 'logs_writer')
    EXECUTE FUNCTION check_log_transfer_gate();
CREATE INDEX log_hosts_revision ON log_hosts(revision);
