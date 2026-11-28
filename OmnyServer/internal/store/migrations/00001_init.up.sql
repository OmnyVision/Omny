CREATE EXTENSION IF NOT EXISTS timescaledb;

CREATE TABLE hstgrp (
    hstgrpid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    internal integer NOT NULL DEFAULT 0,
    flags integer NOT NULL DEFAULT 0
);

CREATE TABLE hosts (
    hostid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    visible_name text NOT NULL DEFAULT '',
    status integer NOT NULL DEFAULT 0,
    flags integer NOT NULL DEFAULT 0,
    description text NOT NULL DEFAULT '',
    proxyid bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE hosts_groups (
    hostgroupid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    groupid bigint NOT NULL REFERENCES hstgrp(hstgrpid) ON DELETE CASCADE
);

CREATE TABLE interface (
    interfaceid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    type integer NOT NULL DEFAULT 1,
    main integer NOT NULL DEFAULT 1,
    useip integer NOT NULL DEFAULT 1,
    ip text NOT NULL DEFAULT '',
    dns text NOT NULL DEFAULT '',
    port text NOT NULL DEFAULT '10050',
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    bulk integer NOT NULL DEFAULT 0
);

CREATE TABLE applications (
    applicationid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    name text NOT NULL
);

CREATE TABLE items (
    itemid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    name text NOT NULL,
    key_ text NOT NULL,
    type integer NOT NULL DEFAULT 0,
    value_type integer NOT NULL DEFAULT 0,
    delay text NOT NULL DEFAULT '60',
    history text NOT NULL DEFAULT '90d',
    trends text NOT NULL DEFAULT '365d',
    units text NOT NULL DEFAULT '',
    status integer NOT NULL DEFAULT 0,
    templateid bigint,
    valuemapid bigint,
    params jsonb NOT NULL DEFAULT '{}'::jsonb,
    preprocessing jsonb NOT NULL DEFAULT '[]'::jsonb,
    tags jsonb NOT NULL DEFAULT '[]'::jsonb,
    master_itemid bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (hostid, key_)
);

CREATE TABLE items_applications (
    itemappid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    itemid bigint NOT NULL REFERENCES items(itemid) ON DELETE CASCADE,
    applicationid bigint NOT NULL REFERENCES applications(applicationid) ON DELETE CASCADE
);

CREATE TABLE templates (
    templateid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT ''
);

CREATE TABLE hosts_templates (
    hosttemplateid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    templateid bigint NOT NULL REFERENCES templates(templateid) ON DELETE CASCADE
);

CREATE TABLE hostmacro (
    hostmacroid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    macro text NOT NULL,
    value text NOT NULL,
    description text NOT NULL DEFAULT ''
);

-- History tables (hypertables)
CREATE TABLE history (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    value double precision NOT NULL
);
CREATE TABLE history_uint (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    value bigint NOT NULL
);
CREATE TABLE history_str (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    value text NOT NULL
);
CREATE TABLE history_text (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    value text NOT NULL
);
CREATE TABLE history_log (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    ns integer NOT NULL DEFAULT 0,
    value text NOT NULL,
    logeventid integer NOT NULL DEFAULT 0,
    severity integer NOT NULL DEFAULT 0,
    source text NOT NULL DEFAULT '',
    timestamp bigint NOT NULL DEFAULT 0
);
CREATE TABLE trends (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    num integer NOT NULL DEFAULT 0,
    value_min double precision NOT NULL,
    value_avg double precision NOT NULL,
    value_max double precision NOT NULL
);
CREATE TABLE trends_uint (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    num integer NOT NULL DEFAULT 0,
    value_min bigint NOT NULL,
    value_avg bigint NOT NULL,
    value_max bigint NOT NULL
);

SELECT create_hypertable('history', 'clock', chunk_time_interval => 86400, if_not_exists => TRUE);
SELECT create_hypertable('history_uint', 'clock', chunk_time_interval => 86400, if_not_exists => TRUE);
SELECT create_hypertable('history_str', 'clock', chunk_time_interval => 86400, if_not_exists => TRUE);
SELECT create_hypertable('history_text', 'clock', chunk_time_interval => 86400, if_not_exists => TRUE);
SELECT create_hypertable('history_log', 'clock', chunk_time_interval => 86400, if_not_exists => TRUE);
SELECT create_hypertable('trends', 'clock', chunk_time_interval => 2592000, if_not_exists => TRUE);
SELECT create_hypertable('trends_uint', 'clock', chunk_time_interval => 2592000, if_not_exists => TRUE);

CREATE INDEX idx_history_itemid_clock ON history (itemid, clock DESC);
CREATE INDEX idx_history_uint_itemid_clock ON history_uint (itemid, clock DESC);
