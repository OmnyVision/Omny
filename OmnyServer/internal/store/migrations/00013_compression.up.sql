-- TimescaleDB compression for old chunks + indexes for hot read paths.
-- NOTE: history*/trends* use an INTEGER time dimension (epoch seconds), so
-- compress_after must be an integer duration (seconds), not an interval.

-- Сжатие числовых history-таблиц: сегментируем по itemid, упорядочиваем по clock.
ALTER TABLE history SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('history', compress_after => 604800, if_not_exists => TRUE);

ALTER TABLE history_uint SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('history_uint', compress_after => 604800, if_not_exists => TRUE);

ALTER TABLE history_str SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('history_str', compress_after => 604800, if_not_exists => TRUE);

ALTER TABLE history_text SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('history_text', compress_after => 604800, if_not_exists => TRUE);

ALTER TABLE history_log SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('history_log', compress_after => 604800, if_not_exists => TRUE);

ALTER TABLE trends SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('trends', compress_after => 2592000, if_not_exists => TRUE);

ALTER TABLE trends_uint SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'itemid',
    timescaledb.compress_orderby = 'clock DESC'
);
SELECT add_compression_policy('trends_uint', compress_after => 2592000, if_not_exists => TRUE);

-- Индексы для горячих путей чтения.
CREATE INDEX IF NOT EXISTS idx_problem_open ON problem (r_eventid, eventid DESC);
CREATE INDEX IF NOT EXISTS idx_events_clock ON events (clock DESC);
CREATE INDEX IF NOT EXISTS idx_auditlog_clock ON auditlog (clock DESC);
