CREATE TABLE logs_access_authority (
    singleton boolean PRIMARY KEY CHECK(singleton),
    generation bigint NOT NULL, epoch bigint NOT NULL, policy_hash bytea
);
INSERT INTO logs_access_authority VALUES(true,0,0,NULL);
CREATE INDEX logs_host_owners ON logs_host_events(name,hostid);
