CREATE TABLE vm_logs (
    logid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    source text NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    severity text NOT NULL DEFAULT 'INFO',
    message text NOT NULL
);
CREATE INDEX idx_vm_logs_host_clock ON vm_logs (hostid, clock DESC);
CREATE INDEX idx_vm_logs_source ON vm_logs (source);
