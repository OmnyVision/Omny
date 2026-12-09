CREATE TABLE log_hosts (
    hostid bigint PRIMARY KEY,
    deleted boolean NOT NULL DEFAULT false
);

CREATE TABLE vm_logs (
    logid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES log_hosts(hostid),
    source text NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    severity text NOT NULL DEFAULT 'INFO',
    message text NOT NULL,
    sample_id text
);
CREATE INDEX vm_logs_host_page ON vm_logs (hostid, clock DESC, logid DESC);
CREATE INDEX vm_logs_source_page ON vm_logs (hostid, source, clock DESC, logid DESC);
GRANT SELECT ON vm_logs, log_hosts, logs_schema_version TO logs_reader;
