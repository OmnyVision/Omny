package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"omny.dev/server/internal/model"
)

const hour = int64(3600)
const day = 24 * hour
const week = 7 * day

func bucketStart(clock, span, origin int64) int64 {
	remainder := (clock - origin) % span
	if remainder < 0 {
		remainder += span
	}
	return clock - remainder
}

// pgx executes a batch in one transaction. Only newly accepted numeric values
// reach this function, after receipt deduplication on the acknowledged path.
func queueTrendHours(batch *pgx.Batch, values []model.HistoryValue) {
	var types []int32
	var ids, buckets []int64
	for _, v := range values {
		if v.ValueType != model.ValueTypeFloat && v.ValueType != model.ValueTypeUint {
			continue
		}
		types = append(types, int32(v.ValueType))
		ids = append(ids, int64(v.ItemID))
		buckets = append(buckets, bucketStart(v.Clock, hour, 0))
	}
	if len(ids) == 0 {
		return
	}
	batch.Queue(`WITH touched AS (
   INSERT INTO trend_hour_counts(value_type,itemid,bucket,samples)
   SELECT typ,id,b,count(*) FROM unnest($1::int[],$2::bigint[],$3::bigint[]) AS v(typ,id,b)
   GROUP BY typ,id,b ORDER BY typ,id,b
   ON CONFLICT(value_type,itemid,bucket) DO UPDATE SET samples=trend_hour_counts.samples+excluded.samples
   RETURNING value_type,itemid,bucket)
   INSERT INTO trend_work(span,value_type,itemid,bucket)
   SELECT 3600,value_type,itemid,bucket FROM touched ORDER BY value_type,itemid,bucket
   ON CONFLICT(span,value_type,itemid,bucket) DO UPDATE SET revision=trend_work.revision+1,
   incomplete=false`, types, ids, buckets)
}

// PlanTrendHours scans at most six hours per transaction, including after downtime.
func (p *Postgres) PlanTrendHours(ctx context.Context, now int64, downsample bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var from int64
	if err = tx.QueryRow(ctx, "SELECT next_hour FROM trend_cursor FOR UPDATE").Scan(&from); err != nil {
		return err
	}
	until := min(from+6*hour, bucketStart(now, hour, 0))
	if from >= until {
		return nil
	}
	for _, src := range []struct {
		table string
		typ   int
	}{{"history", 0}, {"history_uint", 3}} {
		_, err = tx.Exec(ctx, `INSERT INTO trend_work(span,value_type,itemid,bucket)
    SELECT DISTINCT 3600,$3::int,itemid,floor(clock::numeric/3600)::bigint*3600 AS bucket FROM `+src.table+`
    WHERE clock >= $1 AND clock < $2 ORDER BY itemid,bucket ON CONFLICT DO NOTHING`, from, until, src.typ)
		if err != nil {
			return err
		}
	}
	// A policy may have been enabled after the lower-level jobs finished.
	if downsample {
		for _, span := range []int64{day, week} {
			origin := int64(0)
			if span == week {
				origin = 4 * day
			}
			boundary := bucketStart(until, span, origin)
			if boundary <= from {
				continue
			}
			for _, typ := range []int{model.ValueTypeFloat, model.ValueTypeUint} {
				job := trendJob{span: span, typ: typ}
				src, _ := job.tables()
				_, err = tx.Exec(ctx, `INSERT INTO trend_work(span,value_type,itemid,bucket)
     SELECT DISTINCT $1::int,$2::int,itemid,$3::bigint FROM `+src+`
     WHERE clock >= $3 AND clock < $4 ORDER BY itemid ON CONFLICT DO NOTHING`, span, typ, boundary-span, boundary)
				if err != nil {
					return err
				}
			}
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE trend_cursor SET next_hour=$1", until); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type trendJob struct {
	span        int64
	typ         int
	item, start int64
}

func (j trendJob) tables() (string, string) {
	src, dst := "history", "trends"
	switch j.span {
	case day:
		src, dst = "trends", "trends_daily"
	case week:
		src, dst = "trends_daily", "trends_weekly"
	}
	if j.typ == model.ValueTypeUint {
		return src + "_uint", dst + "_uint"
	}
	return src, dst
}

// Read the coverage, cleanup watermark, count and source rows in one MVCC
// snapshot. Missing rows (including a dropped Timescale chunk) cannot replace
// an aggregate with a smaller one. Existing pre-upgrade sums are never guessed.
func (j trendJob) rebuild(ctx context.Context, tx pgx.Tx, now int64) (bool, error) {
	// Serialize with per-item cleanup even when it has never run for this item.
	if _, err := tx.Exec(ctx, "INSERT INTO trend_cleanup VALUES($1,0,0) ON CONFLICT DO NOTHING", j.item); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, "SELECT 1 FROM trend_cleanup WHERE itemid=$1 FOR SHARE", j.item); err != nil {
		return false, err
	}
	src, dst := j.tables()
	n, total, lo, hi := "sum(num)", "sum(value_sum)", "min(value_min)", "max(value_max)"
	complete := "bool_and(value_sum IS NOT NULL)"
	days, cutoff := "trends_days", "trends_cutoff"
	maxDays := 365
	if j.span == hour {
		n, total, lo, hi = "count(*)", "sum(value::numeric)", "min(value)", "max(value)"
		complete = "true"
		days, cutoff = "history_days", "history_cutoff"
		maxDays = 90
	}
	q := fmt.Sprintf(`WITH policy AS (
 SELECT p.%s AS days,p.trends_days AS output_days FROM retention_bindings b JOIN retention_policies p USING(policyid)
 WHERE (b.scope_type='item' AND b.scope_id=$1)
 OR (b.scope_type='group' AND b.scope_id IN (SELECT groupid FROM hosts_groups JOIN items USING(hostid) WHERE itemid=$1))
 OR b.scope_type='global'
 ORDER BY CASE b.scope_type WHEN 'item' THEN 0 WHEN 'group' THEN 1 ELSE 2 END,b.scope_id,b.bindingid LIMIT 1
 ), source AS (SELECT %s AS n,%s AS total,%s AS lo,%s AS hi,%s AS complete
 FROM %s WHERE itemid=$1 AND clock >= $2 AND clock < $3)
 INSERT INTO %s(itemid,clock,num,value_min,value_avg,value_max,value_sum)
 SELECT $1,$2,n,lo,total/n,hi,total FROM source
 WHERE complete AND n>0
 AND n=(SELECT sum(samples) FROM trend_hour_counts WHERE value_type=$4 AND itemid=$1 AND bucket >= $2 AND bucket < $3)
 AND ($2 >= (SELECT complete_from FROM trend_cursor) OR
      (SELECT count(*) FROM trend_hour_counts WHERE verified AND value_type=$4 AND itemid=$1
       AND bucket >= $2 AND bucket < least($3,(SELECT complete_from FROM trend_cursor))) =
      (least($3,(SELECT complete_from FROM trend_cursor))-$2)/3600)
 AND ($2 >= (SELECT %s FROM trend_cleanup WHERE itemid=$1)
      OR (SELECT count(*) FROM trend_hour_counts WHERE verified AND value_type=$4 AND itemid=$1
          AND bucket >= $2 AND bucket < $3) = ($3-$2)/3600)
 AND $2 >= (SELECT trends_cutoff FROM trend_cleanup WHERE itemid=$1)
 AND $2 >= $5::bigint-least(365,coalesce((SELECT output_days FROM policy),365))::bigint*86400
 AND $2 >= $5::bigint - least($6::int,coalesce((SELECT days FROM policy),$6))::bigint*86400
 ON CONFLICT(itemid,clock) DO UPDATE SET (num,value_min,value_avg,value_max,value_sum)=
 (excluded.num,excluded.value_min,excluded.value_avg,excluded.value_max,excluded.value_sum)`, days, n, total, lo, hi, complete, src, dst, cutoff)
	tag, err := tx.Exec(ctx, q, j.item, j.start, j.start+j.span, j.typ, now, maxDays)
	return tag.RowsAffected() == 1, err
}

func (p *Postgres) ProcessTrendJob(ctx context.Context, now int64, downsample bool) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var j trendJob
	err = tx.QueryRow(ctx, `SELECT span,value_type,itemid,bucket FROM trend_work
 WHERE NOT incomplete AND bucket <= $1::bigint-span AND (span=3600 OR $2)
 ORDER BY bucket,span,value_type,itemid LIMIT 1 FOR UPDATE SKIP LOCKED`, now, downsample).Scan(&j.span, &j.typ, &j.item, &j.start)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	done, err := j.rebuild(ctx, tx, now)
	if err != nil {
		return false, err
	}
	const key = " WHERE span=$1 AND value_type=$2 AND itemid=$3 AND bucket=$4"
	sql := "UPDATE trend_work SET incomplete=true" + key
	if done {
		sql = "DELETE FROM trend_work" + key
		if downsample && j.span < week {
			span, origin := day, int64(0)
			if j.span == day {
				span, origin = week, 4*day
			} // 1970-01-05 was Monday.
			_, err = tx.Exec(ctx, `INSERT INTO trend_work(span,value_type,itemid,bucket) VALUES($1,$2,$3,$4)
    ON CONFLICT(span,value_type,itemid,bucket) DO UPDATE SET revision=trend_work.revision+1,incomplete=false`, span, j.typ, j.item, bucketStart(j.start, span, origin))
			if err != nil {
				return false, err
			}
		}
	}
	if _, err = tx.Exec(ctx, sql, j.span, j.typ, j.item, j.start); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
