CREATE TABLE triggers (
    triggerid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    description text NOT NULL,
    expression text NOT NULL,
    priority integer NOT NULL DEFAULT 0,
    status integer NOT NULL DEFAULT 0,
    url text NOT NULL DEFAULT '',
    tags jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE functions (
    functionid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    triggerid bigint NOT NULL REFERENCES triggers(triggerid) ON DELETE CASCADE,
    itemid bigint NOT NULL REFERENCES items(itemid) ON DELETE CASCADE,
    name text NOT NULL,
    parameter text NOT NULL DEFAULT ''
);

CREATE TABLE events (
    eventid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source integer NOT NULL DEFAULT 0,
    object integer NOT NULL DEFAULT 0,
    objectid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    value integer NOT NULL DEFAULT 0,
    acknowledged integer NOT NULL DEFAULT 0,
    name text NOT NULL DEFAULT '',
    severity integer NOT NULL DEFAULT 0
);

CREATE TABLE problem (
    eventid bigint PRIMARY KEY,
    source integer NOT NULL DEFAULT 0,
    object integer NOT NULL DEFAULT 0,
    objectid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    severity integer NOT NULL DEFAULT 0,
    name text NOT NULL DEFAULT '',
    acknowledged integer NOT NULL DEFAULT 0,
    r_eventid bigint,
    r_clock bigint
);

CREATE INDEX idx_functions_itemid ON functions (itemid);
CREATE INDEX idx_problem_objectid ON problem (objectid);
