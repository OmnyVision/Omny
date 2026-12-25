package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/trigger/expression"
)

type observation struct {
	value float64
	empty bool
}

type readings struct {
	values map[expressionKey]observation
	next   time.Time
}

type expressionKey struct{ host, key, fn, arg string }

func keyFor(host, key, fn string, params []string) expressionKey {
	return expressionKey{host, key, fn, strings.Join(params, ",")}
}

func (r *readings) Function(host, key, fn string, params []string) (float64, error) {
	v, ok := r.values[keyFor(host, key, fn, params)]
	if !ok || v.empty {
		return 0, expression.ErrNoData
	}
	return v.value, nil
}

func (r *readings) plan(at time.Time) {
	if r.next.IsZero() || at.Before(r.next) {
		r.next = at
	}
}

// Only the timestamp travels through the presence query, including for logs.
func timestampQuery(all, future bool) string {
	tables := []string{"history", "history_uint"}
	if all {
		tables = append(tables, "history_str", "history_text", "history_log")
	}
	where, order := "clock BETWEEN $2 AND $4 AND (clock,ns)>($2,$3) AND (clock,ns)<=($4,$5)", "clock DESC,ns DESC"
	if future {
		where, order = "clock >= $2 AND (clock,ns)>($2,$3)", "clock,ns"
	}
	parts := make([]string, 0, len(tables))
	for _, table := range tables {
		parts = append(parts, "(SELECT clock,ns FROM "+table+" WHERE itemid=$1 AND "+where+" ORDER BY "+order+" LIMIT 1)")
	}
	return strings.Join(parts, " UNION ALL ") + " ORDER BY " + order + " LIMIT 1"
}

// Only three statement shapes are used. Build them once, outside the hot path.
var (
	lastPresenceSQL = timestampQuery(true, false)
	nextPresenceSQL = timestampQuery(true, true)
	nextNumericSQL  = timestampQuery(false, true)
)

func timestamp(ctx context.Context, tx pgx.Tx, query string, args ...any) (time.Time, error) {
	var sec, ns int64
	err := tx.QueryRow(ctx, query, args...).Scan(&sec, &ns)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, ns), nil
}

func (r *readings) read(ctx context.Context, tx pgx.Tx, item int64, ref expression.FuncNode, at time.Time) error {
	key := keyFor(ref.Host, ref.ItemKey, ref.Function, ref.Params)
	if _, ok := r.values[key]; ok {
		return nil
	}
	w, err := expression.ParseWindow(ref.Function, ref.Params)
	if err != nil {
		return err
	}
	all := ref.Function == "nodata"
	query := nextNumericSQL
	if all {
		query = nextPresenceSQL
	}
	future, err := timestamp(ctx, tx, query, item, at.Unix(), at.Nanosecond())
	if err != nil {
		return fmt.Errorf("future sample: %w", err)
	}
	if !future.IsZero() {
		r.plan(future)
	}
	from := at.Add(-w.Period)
	lower := from.Nanosecond()
	if w.Period == 0 {
		from = at.Add(-time.Hour)
		lower = -1 // legacy hour includes the entire first second
	}
	args := []any{item, from.Unix(), lower, at.Unix(), at.Nanosecond()}
	var edge time.Time
	var result observation
	if all {
		edge, err = timestamp(ctx, tx, lastPresenceSQL, args...)
		if edge.IsZero() {
			result.value = 1
		}
	} else {
		result, edge, err = numericWindow(ctx, tx, ref.Function, w, args)
	}
	if err != nil {
		return fmt.Errorf("trigger window: %w", err)
	}
	if !edge.IsZero() && w.Limit == 0 {
		if w.Period == 0 {
			r.plan(time.Unix(edge.Unix()+3601, 0))
		} else {
			r.plan(edge.Add(w.Period))
		}
	}
	r.values[key] = result
	return nil
}

func numericWindow(ctx context.Context, tx pgx.Tx, fn string, w expression.Window, args []any) (observation, time.Time, error) {
	where := "itemid=$1 AND clock BETWEEN $2 AND $4 AND (clock,ns)>($2,$3) AND (clock,ns)<=($4,$5)"
	if w.Limit > 0 {
		where = "itemid=$1 AND clock <= $2 AND (clock,ns)<=($2,$3)"
		args = []any{args[0], args[3], args[4]}
	}
	limit := w.Limit
	switch fn {
	case "last":
		limit = 1
	case "change", "diff":
		limit = 2
	}
	order := ""
	if limit > 0 {
		args = append(args, limit)
		order = fmt.Sprintf(" ORDER BY clock DESC,ns DESC,value DESC LIMIT $%d", len(args))
	}
	// Limit each branch as well as the merge. Equal timestamps keep their
	// multiplicity and use numeric value as the tie breaker.
	union := "(SELECT clock,ns,value FROM history WHERE " + where + order + ") UNION ALL (SELECT clock,ns,value FROM history_uint WHERE " + where + order + ")" + order
	var aggregate string
	switch fn {
	case "count":
		aggregate = "count(*)::float8"
	case "sum", "max", "min", "avg":
		aggregate = fn + "(value)::float8"
	case "last":
		aggregate = "max(value)"
	case "change", "diff":
		aggregate = "coalesce((array_agg(value ORDER BY clock DESC,ns DESC,value DESC))[1]-(array_agg(value ORDER BY clock DESC,ns DESC,value DESC))[2],0)"
	default:
		return observation{}, time.Time{}, fmt.Errorf("unknown aggregate %q", fn)
	}
	var value *float64
	var oldest []int64
	err := tx.QueryRow(ctx, "SELECT "+aggregate+",min(ARRAY[clock,ns::bigint]) FROM ("+union+") points", args...).Scan(&value, &oldest)
	if err != nil {
		return observation{}, time.Time{}, err
	}
	var edge time.Time
	if len(oldest) == 2 {
		edge = time.Unix(oldest[0], oldest[1])
	}
	if value == nil {
		return observation{empty: true}, edge, nil
	}
	if fn == "diff" {
		*value = math.Abs(*value)
	}
	return observation{value: *value}, edge, nil
}
