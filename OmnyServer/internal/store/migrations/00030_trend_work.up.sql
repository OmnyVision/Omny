-- Epoch seconds, UTC. The cursor denotes the first hour not yet scanned.
CREATE TABLE trend_cursor (
    singleton boolean PRIMARY KEY CHECK (singleton),
    next_hour bigint NOT NULL,
    complete_from bigint NOT NULL
);
WITH boundary AS (SELECT (floor(extract(epoch FROM now()) / 3600)::bigint + 1)*3600 AS first_hour)
INSERT INTO trend_cursor
SELECT true, first_hour-3600,
    CASE WHEN EXISTS (SELECT 1 FROM items) OR EXISTS (SELECT 1 FROM history) OR EXISTS (SELECT 1 FROM history_uint)
           OR EXISTS (SELECT 1 FROM trends) OR EXISTS (SELECT 1 FROM trends_uint)
         THEN first_hour ELSE 0 END
FROM boundary;

-- Counts survive raw retention and are independent of the rounded averages.
CREATE TABLE trend_hour_counts (
    value_type integer NOT NULL, itemid bigint NOT NULL, bucket bigint NOT NULL,
    samples bigint NOT NULL, verified boolean NOT NULL DEFAULT false, PRIMARY KEY(value_type,itemid,bucket)
);
CREATE TABLE trend_work (
    span integer NOT NULL CHECK (span IN (3600,86400,604800)),
    value_type integer NOT NULL CHECK (value_type IN (0,3)),
    itemid bigint NOT NULL, bucket bigint NOT NULL, revision bigint NOT NULL DEFAULT 1,
    queued_at timestamptz NOT NULL DEFAULT now(), incomplete boolean NOT NULL DEFAULT false,
    PRIMARY KEY(span,value_type,itemid,bucket)
);
CREATE INDEX trend_work_pending ON trend_work(span,bucket,queued_at) WHERE NOT incomplete;
CREATE TABLE trend_cleanup (
    itemid bigint PRIMARY KEY, history_cutoff bigint NOT NULL, trends_cutoff bigint NOT NULL
);
ALTER TABLE trends ADD COLUMN value_sum numeric;
ALTER TABLE trends_uint ADD COLUMN value_sum numeric;
ALTER TABLE trends_daily ADD COLUMN value_sum numeric;
ALTER TABLE trends_daily_uint ADD COLUMN value_sum numeric;
ALTER TABLE trends_weekly ADD COLUMN value_sum numeric;
ALTER TABLE trends_weekly_uint ADD COLUMN value_sum numeric;

CREATE VIEW trend_work_status AS
SELECT next_hour, greatest(0, floor(extract(epoch FROM now())/3600)::bigint*3600-next_hour) AS cursor_lag_seconds,
       (SELECT now()-min(queued_at) FROM trend_work WHERE NOT incomplete AND bucket<=extract(epoch FROM now())-span) AS oldest_ready_age,
       (SELECT count(*) FROM trend_work WHERE incomplete) AS insufficient_source_intervals
FROM trend_cursor;

-- Run after independently verifying a complete legacy/restored hour against backup.
-- Serialize with ingest via the count row; all changes roll back on mismatch.
CREATE FUNCTION confirm_trend_hour(typ integer, id bigint, hour_start bigint, expected bigint)
RETURNS void LANGUAGE plpgsql STRICT AS $$
DECLARE actual bigint;
BEGIN
    IF typ NOT IN (0,3) OR expected < 0 OR hour_start % 3600 <> 0
        OR hour_start+3600 > extract(epoch FROM now()) THEN
        RAISE EXCEPTION 'invalid closed numeric hour';
    END IF;
    INSERT INTO trend_hour_counts(value_type,itemid,bucket,samples,verified)
    VALUES(typ,id,hour_start,expected,true)
    ON CONFLICT(value_type,itemid,bucket) DO UPDATE SET samples=excluded.samples,verified=true;
    IF typ=0 THEN
        SELECT count(*) INTO actual FROM history WHERE itemid=id AND clock>=hour_start AND clock<hour_start+3600;
    ELSE
        SELECT count(*) INTO actual FROM history_uint WHERE itemid=id AND clock>=hour_start AND clock<hour_start+3600;
    END IF;
    IF actual<>expected THEN RAISE EXCEPTION 'expected % samples, found %',expected,actual; END IF;
    IF expected>0 THEN
        INSERT INTO trend_work(span,value_type,itemid,bucket) VALUES(3600,typ,id,hour_start)
        ON CONFLICT(span,value_type,itemid,bucket) DO UPDATE SET incomplete=false,revision=trend_work.revision+1;
    ELSE
        -- A verified empty hour can complete the coverage of an old day.
        UPDATE trend_work SET incomplete=false, revision=revision+1
        WHERE value_type=typ AND itemid=id AND span IN (86400,604800)
          AND bucket<=hour_start AND bucket+span>hour_start;
    END IF;
END;
$$;
