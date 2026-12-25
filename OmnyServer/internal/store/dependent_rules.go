package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/preproc"
)

const maxDependentDepth = 16

func checkPath(path []int64, target int64) string {
	if slices.Contains(path, target) {
		return "cycle"
	}
	if len(path) > maxDependentDepth {
		return "depth"
	}
	return ""
}

// The persisted path protects against rewiring between commits. A bounded
// walk of current ancestors also catches cycles entered via direct imports.
func (j dependentJob) graph(ctx context.Context, tx pgx.Tx) (string, error) {
	if reason := checkPath(j.path, j.target); reason != "" {
		return reason, nil
	}
	var result string

	err := tx.QueryRow(ctx, `WITH RECURSIVE ancestors AS (
 SELECT itemid,type,master_itemid,ARRAY[itemid] AS seen,false AS cycle
 FROM items WHERE itemid=$1
 UNION ALL
 SELECT i.itemid,i.type,i.master_itemid,a.seen||i.itemid,i.itemid=ANY(a.seen)
 FROM ancestors a JOIN items i ON i.itemid=a.master_itemid
 WHERE a.type=18 AND NOT a.cycle AND cardinality(a.seen)<=$2)
 SELECT CASE WHEN bool_or(cycle) THEN 'cycle'
 WHEN bool_or(type<>18) THEN ''
 WHEN max(cardinality(seen))>$2 THEN 'depth' ELSE 'invalid_source' END FROM ancestors`, j.target, maxDependentDepth).Scan(&result)
	return result, err
}

func (j dependentJob) apply(ctx context.Context, tx pgx.Tx) (string, error) {
	var raw []byte
	var typ int
	// Acquire the source before locking the child, as ingestion and LLD do.
	err := tx.QueryRow(ctx, `WITH source AS MATERIALIZED (
 SELECT itemid FROM items WHERE itemid=$2 FOR SHARE)
 SELECT i.value_type,i.preprocessing`+activeDependency+`
 AND i.itemid=$1 AND i.master_itemid=(SELECT itemid FROM source) AND i.dependent_version=$3 FOR SHARE OF i,h,a,ah`, j.target, j.value.ItemID, j.version).Scan(&typ, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "changed", nil
	}
	if err != nil {
		return "", err
	}
	if reason, err := j.graph(ctx, tx); err != nil || reason != "" {
		return reason, err
	}
	var chain preproc.Chain
	if json.Unmarshal(raw, &chain) != nil {
		return "invalid_rule", nil
	}
	state := dependentState{tx: tx}
	v := j.value
	v.ItemID = uint64(j.target)
	v.ValueType = typ
	v.Value, err = chain.ApplyContext(ctx, v.ItemID, &state, v.Value, v.Clock)
	if state.err != nil {
		return "", state.err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, preproc.ErrDrop) {
		return "dropped", nil
	}
	if err != nil {
		return "invalid_rule", nil
	}
	result := Sample{Value: v}
	if !utf8.ValidString(v.Value) || result.invalidReason() != "" {
		return "invalid_value", nil
	}
	batch := &pgx.Batch{}
	if err := result.queue(batch); err != nil {
		return "", err
	}
	values := []model.HistoryValue{v}
	queueTrendHours(batch, values)
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return "", err
	}
	return "stored", queueDependents(ctx, tx, values, nil, j.input, j.path)
}

// A fallback may recover a bad value, never a failed database operation.
type dependentState struct {
	tx  pgx.Tx
	err error
}

func (s *dependentState) GetPreprocessingState(ctx context.Context, id uint64, key string) (model.PreprocessingState, error) {
	if s.err != nil {
		return model.PreprocessingState{}, s.err
	}
	v, err := readPreprocessingState(ctx, s.tx, id, "dependent:"+key)
	s.err = err
	return v, err
}

func (s *dependentState) SetPreprocessingState(ctx context.Context, id uint64, key string, v model.PreprocessingState) error {
	if s.err == nil {
		s.err = writePreprocessingState(ctx, s.tx, id, "dependent:"+key, v)
	}
	return s.err
}
