-- Гибкая модель retention/downsampling.

CREATE TABLE retention_policies (
    policyid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    history_days int NOT NULL DEFAULT 90,
    trends_days int NOT NULL DEFAULT 365,
    compression_days int,
    downsample_enabled boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE retention_bindings (
    bindingid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policyid bigint NOT NULL REFERENCES retention_policies(policyid) ON DELETE CASCADE,
    scope_type text NOT NULL, -- global | group | item
    scope_id bigint,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX idx_retention_bindings_scope ON retention_bindings (scope_type, scope_id);
CREATE INDEX idx_retention_bindings_policyid ON retention_bindings (policyid);

-- Downsampling: суточные и недельные рулоны часовых трендов (float).
CREATE TABLE trends_daily (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    num integer NOT NULL DEFAULT 0,
    value_min double precision NOT NULL,
    value_avg double precision NOT NULL,
    value_max double precision NOT NULL,
    PRIMARY KEY (itemid, clock)
);
SELECT create_hypertable('trends_daily', 'clock', chunk_time_interval => 2592000, if_not_exists => TRUE);

CREATE TABLE trends_weekly (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    num integer NOT NULL DEFAULT 0,
    value_min double precision NOT NULL,
    value_avg double precision NOT NULL,
    value_max double precision NOT NULL,
    PRIMARY KEY (itemid, clock)
);
SELECT create_hypertable('trends_weekly', 'clock', chunk_time_interval => 2592000, if_not_exists => TRUE);
