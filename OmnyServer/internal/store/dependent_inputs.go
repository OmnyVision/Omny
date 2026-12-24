package store

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

const activeDependency = ` FROM items i JOIN hosts h USING(hostid)
 JOIN items a ON a.itemid=i.master_itemid JOIN hosts ah ON ah.hostid=a.hostid
 WHERE i.type=18 AND i.status=0 AND h.status=0 AND a.status=0 AND ah.status=0
 AND coalesce(i.proxy_id,h.proxyid,0)=0`

// Lock direct destinations in a common order before assigning input IDs.
// The transaction locks serialize producers, including imports without a receipt.
// Negative item IDs occupy a separate advisory lock range.
func queueDependents(ctx context.Context, tx pgx.Tx, values []model.HistoryValue, ids []string, parent int64, path []int64) error {
	if len(values) == 0 {
		return nil
	}
	sources := make([]int64, len(values))
	for i, v := range values {
		sources[i] = int64(v.ItemID)
	}
	rows, err := tx.Query(ctx, `SELECT i.master_itemid,i.itemid,i.dependent_version
`+activeDependency+` AND i.master_itemid=ANY($1)
 ORDER BY i.itemid FOR SHARE OF i,h,a,ah`, sources)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := make(map[int64]int)
	var masters, targets, versions []int64
	for rows.Next() {
		var master, target, version int64
		if err := rows.Scan(&master, &target, &version); err != nil {
			return err
		}
		counts[master]++
		masters = append(masters, master)
		targets = append(targets, target)
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil || len(targets) == 0 {
		return err
	}
	var inputs []dependentInput
	for i, v := range values {
		if counts[sources[i]] == 0 {
			continue
		}
		var id string
		if ids != nil {
			id = ids[i]
		}
		inputs = append(inputs, dependentInput{canonicalValue(v), id, counts[sources[i]]})
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		return err
	}
	// A separate statement makes the lock-before-sequence boundary explicit.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(-id) FROM unnest($1::bigint[]) AS t(id) ORDER BY id`, targets); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH inputs AS (
 INSERT INTO dependent_inputs(source_id,sample_id,parent_input,clock,ns,value_type,payload,path,remaining)
 SELECT (v->>'itemid')::bigint,nullif(id,''),nullif($2::bigint,0),(v->>'clock')::bigint,
 (v->>'ns')::int,(v->>'value_type')::int,v,array_append($3::bigint[],(v->>'itemid')::bigint),n
 FROM ROWS FROM(jsonb_to_recordset($1::jsonb) AS (v jsonb,id text,n int)) WITH ORDINALITY AS d ORDER BY ordinality
 RETURNING input_id,source_id)
 INSERT INTO dependent_work(input_id,target_id,rule_version)
 SELECT input_id,target,version FROM inputs JOIN unnest($4::bigint[],$5::bigint[],$6::bigint[])
 AS edges(source_id,target,version) USING(source_id)`, data, parent, path, masters, targets, versions)
	return err
}

type dependentInput struct {
	Value model.HistoryValue `json:"v"`
	ID    string             `json:"id"`
	Count int                `json:"n"`
}

// queueHistory has already validated and converted the numeric input.
func canonicalValue(v model.HistoryValue) model.HistoryValue {
	switch v.ValueType {
	case model.ValueTypeFloat:
		f, _ := strconv.ParseFloat(v.Value, 64)
		v.Value = strconv.FormatFloat(f, 'f', -1, 64)
	case model.ValueTypeUint:
		u, _ := strconv.ParseUint(v.Value, 10, 63)
		v.Value = strconv.FormatUint(u, 10)
	case model.ValueTypeLog:
		if v.Timestamp == 0 {
			v.Timestamp = v.Clock
		}
	}
	if v.ValueType != model.ValueTypeLog {
		v.Timestamp = 0
		v.Source = ""
		v.LogEventID = 0
		v.Severity = 0
	}
	return v
}
