CREATE TABLE problem_hosts (
    eventid bigint PRIMARY KEY REFERENCES problem(eventid) ON DELETE CASCADE,
    hostid bigint CHECK (hostid > 0),
    host_name text NOT NULL,
    CHECK (hostid IS NOT NULL OR host_name = '')
);

CREATE INDEX idx_functions_trigger_order ON functions(triggerid, functionid);
