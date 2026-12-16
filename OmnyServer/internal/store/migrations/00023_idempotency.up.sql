-- TimescaleDB 2.16 cannot build a unique index while compression is enabled.
-- Keep the existing jobs (including their IDs and schedules) and restore only
-- chunks which were compressed. The migrator runs this file in one transaction.
LOCK TABLE trends, trends_uint IN ACCESS EXCLUSIVE MODE;
DO $$
DECLARE
    trend regclass;
    settings timescaledb_information.hypertable_compression_settings%ROWTYPE;
    compressed_chunks regclass[];
    chunk regclass;
    table_name text;
BEGIN
    FOREACH table_name IN ARRAY ARRAY['trends', 'trends_uint'] LOOP
        trend := format('%I.%I', current_schema(), table_name)::regclass;
        SELECT s.* INTO settings
        FROM timescaledb_information.hypertable_compression_settings s
        JOIN timescaledb_information.hypertables h ON h.hypertable_schema = current_schema()
            AND h.hypertable_name = table_name
        WHERE s.hypertable = trend AND h.compression_enabled;

        IF settings.hypertable IS NOT NULL THEN
            -- Automatic merging on recompression could change the chunk boundaries.
            IF settings.compress_interval_length IS NOT NULL THEN
                EXECUTE format('ALTER TABLE %s SET (timescaledb.compress_chunk_time_interval = 0)', trend);
            END IF;
            SELECT ARRAY(
                SELECT format('%I.%I', chunk_schema, chunk_name)::regclass
                FROM timescaledb_information.chunks
                WHERE hypertable_schema = current_schema() AND hypertable_name = table_name
                  AND is_compressed ORDER BY range_start_integer
            ) INTO compressed_chunks;
            FOREACH chunk IN ARRAY compressed_chunks LOOP
                PERFORM decompress_chunk(chunk);
            END LOOP;
            EXECUTE format('ALTER TABLE %s SET (timescaledb.compress = false)', trend);
        END IF;

        -- Conflicting legacy aggregates require an operator's decision.
        -- A unique violation rolls back both tables without discarding any row.
        EXECUTE format('CREATE UNIQUE INDEX %I ON %s (itemid, clock)',
                       'idx_' || table_name || '_itemid_clock', trend);

        IF settings.hypertable IS NOT NULL THEN
            EXECUTE format('ALTER TABLE %s SET (timescaledb.compress,
                           timescaledb.compress_segmentby = %L, timescaledb.compress_orderby = %L)',
                           trend, coalesce(settings.segmentby, ''), coalesce(settings.orderby, ''));
            FOREACH chunk IN ARRAY compressed_chunks LOOP
                PERFORM compress_chunk(chunk);
            END LOOP;
            IF settings.compress_interval_length IS NOT NULL THEN
                -- The 2.16 reloption parser takes an interval in microseconds;
                -- the view exposes its raw integer value for a bigint dimension.
                EXECUTE format('ALTER TABLE %s SET (timescaledb.compress_chunk_time_interval = %L)',
                               trend, settings.compress_interval_length || ' microseconds');
            END IF;
        END IF;
    END LOOP;
END $$;

CREATE UNIQUE INDEX idx_alerts_dedupe_key ON alerts (dedupe_key) WHERE dedupe_key != '';
