CREATE TABLE users (
    userid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username text NOT NULL UNIQUE,
    passwd text NOT NULL,
    role text NOT NULL DEFAULT 'user',
    status integer NOT NULL DEFAULT 0
);

CREATE TABLE auditlog (
    auditid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    userid bigint,
    clock bigint NOT NULL,
    action text NOT NULL,
    resourcetype text NOT NULL,
    resourceid bigint,
    details text NOT NULL DEFAULT ''
);
