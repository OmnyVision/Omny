-- Run via psql in a rehearsal DB with -v hostid=N -v page_offset=N.
SELECT set_config('omny_bench.host', :'hostid', false) AS host_setting,
       set_config('omny_bench.page_offset', :'page_offset', false) AS offset_setting \gset
CREATE TEMP TABLE timings(operation text, ms double precision);
DO $$
DECLARE
    host_id bigint := current_setting('omny_bench.host')::bigint;
    page_offset integer := current_setting('omny_bench.page_offset')::integer;
    source_tables text := ' FROM vm_logs l ';
    predicate text;
    started timestamptz;
    filtered boolean;
    label text;
BEGIN
    IF to_regclass('log_hosts') IS NOT NULL THEN
        source_tables := source_tables || 'JOIN log_hosts h USING(hostid) ';
    END IF;
    FOR i IN 1..30 LOOP
        FOREACH filtered IN ARRAY ARRAY[false,true] LOOP
            predicate := ' WHERE l.hostid=$1 ';
            IF to_regclass('log_hosts') IS NOT NULL THEN predicate := predicate || ' AND NOT h.deleted '; END IF;
            label := 'all';
            IF filtered THEN
                predicate := predicate || ' AND l.source=''omny-load'' ';
                label := 'source';
            END IF;
            started := clock_timestamp();
            EXECUTE 'SELECT count(*)' || source_tables || predicate USING host_id;
            INSERT INTO timings VALUES ('count_' || label, 1000*extract(epoch FROM clock_timestamp()-started));
            started := clock_timestamp();
            EXECUTE 'SELECT l.logid,l.hostid,l.source,l.clock,l.ns,l.severity,l.message' ||
                source_tables || predicate || ' ORDER BY l.clock DESC,l.logid DESC LIMIT 20 OFFSET $2'
                USING host_id,page_offset;
            INSERT INTO timings VALUES ('page_' || label, 1000*extract(epoch FROM clock_timestamp()-started));
        END LOOP;
    END LOOP;
END $$;
SELECT json_object_agg(operation,json_build_object('p95_ms',p95,'p99_ms',p99))
FROM (SELECT operation,percentile_disc(.95) WITHIN GROUP (ORDER BY ms) AS p95,
      percentile_disc(.99) WITHIN GROUP (ORDER BY ms) AS p99 FROM timings GROUP BY operation) q;
