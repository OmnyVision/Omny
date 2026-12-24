package store

import (
	"bytes"
	"context"

	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/model"
)

// Адрес источника для сверки квитанции после изменения конфигурации.
type Address struct {
	Host   string
	Key    string
	HostID uint64
	ItemID uint64
}

// Сверка всех переданных компонентов адреса с сохранённым источником.
func (a Address) Matches(b Address) bool {
	return (a.Host == "" || a.Host == b.Host) && (a.Key == "" || a.Key == b.Key) && (a.HostID == 0 || a.HostID == b.HostID) && (a.ItemID == 0 || a.ItemID == b.ItemID)
}

// Подготовленная запись, её исходный отпечаток и результат проверки конфигурации.
type Sample struct {
	AwaitConfig  bool
	AllowedHosts []string
	Requested    Address
	Address      Address
	ID           string
	Hash         [32]byte
	Value        model.HistoryValue
	Reason       string
}

// Отпечаток с типом значения, выбранным при первой записи.
func (s Sample) receiptHash(valueType int32) []byte {
	return protocol.ReceiptHash(s.Hash, valueType)
}

// Исход после фиксации партии.
type Outcome struct {
	protocol.SampleResult
	Duplicate bool
}

// Проверка значения по типу и диапазону колонки до открытия транзакции.
func (s Sample) invalidReason() string {
	if s.Requested.HostID > math.MaxInt64 || s.Requested.ItemID > math.MaxInt64 ||
		strings.ContainsRune(s.Address.Host, 0) || strings.ContainsRune(s.Address.Key, 0) {
		return "source_mismatch"
	}
	if s.Reason != "" {
		return s.Reason
	}
	v := s.Value
	if v.NS < 0 || v.NS >= 1e9 || strings.ContainsRune(v.Value, 0) || strings.ContainsRune(v.Source, 0) || v.LogEventID < math.MinInt32 || v.LogEventID > math.MaxInt32 || v.Severity < math.MinInt32 || v.Severity > math.MaxInt32 {
		return "invalid_value"
	}
	switch v.ValueType {
	case model.ValueTypeFloat:
		f, e := strconv.ParseFloat(v.Value, 64)
		if e != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return "invalid_value_type"
		}
	case model.ValueTypeUint:
		if _, e := strconv.ParseUint(v.Value, 10, 63); e != nil {
			return "invalid_value_type"
		}
	case model.ValueTypeStr, model.ValueTypeText, model.ValueTypeLog:
	default:
		return "invalid_value_type"
	}
	return ""
}

// Фиксация квитанций, данных и заданий worker с повтором при взаимной блокировке.
func (p *Postgres) CommitSamples(ctx context.Context, samples []Sample) ([]Outcome, error) {
	defer p.observeQuery(time.Now())
	for i := range samples {
		samples[i].Reason = samples[i].invalidReason()
	}
	for attempt := 0; ; attempt++ {
		out, err := p.commitSamples(ctx, samples)
		var pgerr *pgconn.PgError
		if attempt >= 2 || !errors.As(err, &pgerr) || pgerr.Code != "40P01" {
			return out, err
		}
	}
}

// Квитанция с исходным типом значения и разрешённым адресом записи.
type receipt struct {
	hash      []byte
	address   Address
	valueType int32
}

func readReceipts(ctx context.Context, tx pgx.Tx, ids []string) (map[string]receipt, error) {
	found := make(map[string]receipt)
	if len(ids) == 0 {
		return found, nil
	}
	rows, err := tx.Query(ctx, `SELECT sample_id,payload_hash,source_address,value_type FROM ingest_receipts WHERE sample_id=ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r receipt
		if err := rows.Scan(&id, &r.hash, &r.address, &r.valueType); err != nil {
			return nil, err
		}
		found[id] = r
	}
	return found, rows.Err()
}

func (r receipt) compare(s Sample) Outcome {
	result := Outcome{SampleResult: protocol.SampleResult{SampleID: s.ID, Status: "rejected"}}
	switch {
	case s.AllowedHosts != nil && !slices.Contains(s.AllowedHosts, r.address.Host):
		result.Reason = "source_mismatch"
	case !s.Requested.Matches(r.address) || !bytes.Equal(r.hash, s.receiptHash(r.valueType)):
		result.Reason = "sample_id_conflict"
	default:
		result.Status = "stored"
		result.Duplicate = true
	}
	return result
}

// Захват новых ID уникальным индексом и повторное чтение квитанций конкурирующих транзакций.
func reserve(ctx context.Context, tx pgx.Tx, samples []Sample) (map[string]receipt, error) {
	var ids []string
	var hashes [][]byte
	var addresses []string
	var types []int32
	for _, s := range samples {
		if s.ID == "" || s.Reason != "" {
			continue
		}
		typ := int32(s.Value.ValueType)
		b, err := json.Marshal(s.Address)
		if err != nil {
			return nil, err
		}
		ids = append(ids, s.ID)
		types = append(types, typ)
		addresses = append(addresses, string(b))
		hashes = append(hashes, s.receiptHash(typ))
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `INSERT INTO ingest_receipts(sample_id,payload_hash,source_address,value_type)
 SELECT id,hash,address::jsonb,value_type FROM unnest($1::text[], $2::bytea[], $3::text[], $4::integer[]) AS input(id,hash,address,value_type)
 ORDER BY id ON CONFLICT DO NOTHING RETURNING sample_id`, ids, hashes, addresses, types)
	if err != nil {
		return nil, err
	}
	inserted, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if len(inserted) == len(ids) {
		return nil, nil
	}
	ours := make(map[string]bool, len(inserted))
	for _, id := range inserted {
		ours[id] = true
	}
	var conflicts []string
	for _, id := range ids {
		if !ours[id] {
			conflicts = append(conflicts, id)
		}
	}
	raced, err := readReceipts(ctx, tx, conflicts)
	if err == nil && len(raced) != len(conflicts) {
		return nil, errors.New("conflicting ingest receipt missing")
	}
	return raced, err
}

func (s Sample) queue(b *pgx.Batch) error {
	if err := queueHistory(b, s.Value, s.ID); err != nil {
		return err
	}
	b.Queue(`INSERT INTO item_state(itemid,last_clock) VALUES($1,$2) ON CONFLICT(itemid)
 DO UPDATE SET last_clock=greatest(item_state.last_clock,excluded.last_clock)`, s.Value.ItemID, s.Value.Clock)
	b.Queue(`INSERT INTO ingest_jobs(itemid,sample_id) VALUES($1,NULLIF($2,''))`, s.Value.ItemID, s.ID)
	return nil
}

// Сверка ранее записанных ID до обращения к текущей конфигурации в БД.
func (p *Postgres) commitSamples(ctx context.Context, samples []Sample) ([]Outcome, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL synchronous_commit = on"); err != nil {
		return nil, err
	}
	var ids []string
	for _, s := range samples {
		if protocol.ValidSampleID(s.ID) && s.Reason != "source_mismatch" && s.Reason != "sample_id_conflict" {
			ids = append(ids, s.ID)
		}
	}
	known, err := readReceipts(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Outcome, len(samples))
	var fresh []Sample
	var positions []int
	for i, s := range samples {
		if s.ID != "" && !protocol.ValidSampleID(s.ID) {
			out[i].SampleResult = protocol.SampleResult{SampleID: s.ID, Status: "rejected", Reason: "sample_id_conflict"}
			continue
		}
		if r, ok := known[s.ID]; ok {
			out[i] = r.compare(s)
			continue
		}
		fresh = append(fresh, s)
		positions = append(positions, i)
	}
	if err := classifyMissing(ctx, tx, fresh); err != nil {
		return nil, err
	}
	if err := lockSources(ctx, tx, fresh); err != nil {
		return nil, err
	}
	if err := claimSampleKinds(ctx, tx, fresh); err != nil {
		return nil, err
	}
	raced, err := reserve(ctx, tx, fresh)
	if err != nil {
		return nil, err
	}
	batch := &pgx.Batch{}
	var inserted []model.HistoryValue
	var insertedIDs []string
	for i, s := range fresh {
		at := positions[i]
		if r, ok := raced[s.ID]; ok {
			out[at] = r.compare(s)
			continue
		}
		r := protocol.SampleResult{SampleID: s.ID, Status: "stored", Reason: s.Reason}
		switch s.Reason {
		case "":
			inserted = append(inserted, s.Value)
			insertedIDs = append(insertedIDs, s.ID)
			if err := s.queue(batch); err != nil {
				return nil, err
			}
		case "configuration_unavailable":
			r.Status = "retry"
		default:
			r.Status = "rejected"
		}
		out[at].SampleResult = r
	}
	queueTrendHours(batch, inserted)
	if batch.Len() > 0 {
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return nil, err
		}
	}
	if err := queueDependents(ctx, tx, inserted, insertedIDs, 0, nil); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// Проверка адресов в БД и защита от удаления источника до фиксации партии.
func lockSources(ctx context.Context, tx pgx.Tx, samples []Sample) error {
	var items []int64
	for _, s := range samples {
		if s.Reason != "" {
			continue
		}
		items = append(items, int64(s.Value.ItemID))
	}
	type itemSource struct {
		hostID    uint64
		valueType int
	}
	sources := make(map[uint64]itemSource)
	if len(items) > 0 {
		rows, err := tx.Query(ctx, `SELECT itemid,hostid,value_type FROM items WHERE itemid=ANY($1) ORDER BY itemid FOR SHARE`, items)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id uint64
			var source itemSource
			if err := rows.Scan(&id, &source.hostID, &source.valueType); err != nil {
				rows.Close()
				return err
			}
			sources[id] = source
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for i, s := range samples {
		if s.Reason != "" {
			continue
		}
		source, ok := sources[s.Value.ItemID]
		if !ok {
			samples[i].Reason = "unknown_item"
		} else if s.Address.HostID != 0 && s.Address.HostID != source.hostID {
			samples[i].Reason = "source_mismatch"
		} else if source.valueType != s.Value.ValueType {
			samples[i].Reason = "configuration_unavailable"
		}
	}
	return nil
}

// Различение удалённого источника и отставшего локального снимка после сверки квитанций.
func classifyMissing(ctx context.Context, tx pgx.Tx, samples []Sample) error {
	type missing struct {
		Pos    int    `json:"pos"`
		ItemID uint64 `json:"item_id"`
		Host   string `json:"host"`
		Key    string `json:"item_key"`
	}
	var checks []missing
	for i, s := range samples {
		if s.Reason == "configuration_unavailable" && !s.AwaitConfig {
			checks = append(checks, missing{i, s.Requested.ItemID, s.Requested.Host, s.Requested.Key})
		}
	}
	if len(checks) == 0 {
		return nil
	}
	b, err := json.Marshal(checks)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT q.pos FROM jsonb_to_recordset($1::jsonb)
 AS q(pos integer,item_id numeric,host text,item_key text)
 WHERE CASE WHEN q.item_id<>0 THEN NOT EXISTS(SELECT FROM items WHERE itemid=q.item_id)
 ELSE NOT EXISTS(SELECT FROM items i JOIN hosts h ON h.hostid=i.hostid WHERE h.name=q.host AND i.key_=q.item_key) END`, string(b))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		if err := rows.Scan(&i); err != nil {
			return err
		}
		samples[i].Reason = "unknown_item"
	}
	return rows.Err()
}
