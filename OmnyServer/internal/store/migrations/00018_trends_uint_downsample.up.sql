-- Downsampling для unsigned-трендов (суточные и недельные рулоны).

CREATE TABLE trends_daily_uint (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    num integer NOT NULL DEFAULT 0,
    value_min bigint NOT NULL,
    value_avg bigint NOT NULL,
    value_max bigint NOT NULL,
    PRIMARY KEY (itemid, clock)
);
SELECT create_hypertable('trends_daily_uint', 'clock', chunk_time_interval => 2592000, if_not_exists => TRUE);

CREATE TABLE trends_weekly_uint (
    itemid bigint NOT NULL,
    clock bigint NOT NULL,
    num integer NOT NULL DEFAULT 0,
    value_min bigint NOT NULL,
    value_avg bigint NOT NULL,
    value_max bigint NOT NULL,
    PRIMARY KEY (itemid, clock)
);
SELECT create_hypertable('trends_weekly_uint', 'clock', chunk_time_interval => 2592000, if_not_exists => TRUE);
