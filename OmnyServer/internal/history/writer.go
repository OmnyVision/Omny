package history

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"

	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/metrics"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

const MaxSamples = 1000
const MaxBytes = 1 << 20
const RequestTimeout = 15 * time.Second

// Приём ограниченного числа партий до завершения записи в PostgreSQL.
type Writer struct {
	route        *LogRoute
	st           store.Store
	log          zerolog.Logger
	metrics      *metrics.Registry
	batchMu      sync.Mutex
	pending      *writeBatch
	slots        chan struct{}
	pendingSlots chan struct{}
	mu           sync.Mutex
	closed       bool
	active       sync.WaitGroup
	transactions sync.WaitGroup
}

func NewWriter(st store.Store, log zerolog.Logger) *Writer {
	return &Writer{st: st, log: log, slots: make(chan struct{}, 16), pendingSlots: make(chan struct{}, 16)}
}

func (w *Writer) SetLogRoute(r *LogRoute) { w.route = r }

func (w *Writer) SetMetrics(m *metrics.Registry) { w.metrics = m }

// Резервирование памяти для одного входящего запроса до чтения тела.
func (w *Writer) Acquire() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	select {
	case w.slots <- struct{}{}:
		w.active.Add(1)
		return true
	default:
		if w.metrics != nil {
			w.metrics.RecordIngest("retry", false)
		}
		return false
	}
}

func (w *Writer) Release() { <-w.slots; w.active.Done() }

// Закрытие входа и ожидание уже принятых партий.
func (w *Writer) StopAdmission() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
}

func (w *Writer) Shutdown(ctx context.Context) {
	w.StopAdmission()
	done := make(chan struct{})
	go func() {
		w.active.Wait()
		w.transactions.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
	case <-done:
	}
}

func validID(id string) bool {
	return len(id) <= 128 && utf8.ValidString(id) && !strings.ContainsRune(id, 0) && strings.TrimSpace(id) == id
}

// Объединение одинаковых ID до транзакции и запрет смешивания двух форматов в одной партии.
func prepare(batch string, samples []store.Sample) ([]store.Sample, error) {
	if len(samples) > MaxSamples || !validID(batch) {
		return nil, errors.New("invalid batch")
	}
	seen := make(map[string]int)
	unique := make([]store.Sample, 0, len(samples))
	for _, s := range samples {
		if !validID(s.ID) || (batch == "") != (s.ID == "") {
			return nil, errors.New("invalid sample ID")
		}
		if s.ID != "" {
			if i, ok := seen[s.ID]; ok {
				if s.Hash != unique[i].Hash || !s.Address.Matches(unique[i].Address) || !unique[i].Address.Matches(s.Address) {
					unique[i].Reason = "sample_id_conflict"
				} else if unique[i].Reason != "sample_id_conflict" && (s.Reason == "source_mismatch" || (s.Reason == "assignment_unavailable" && unique[i].Reason == "")) {
					unique[i].Reason = s.Reason
				}
				continue
			}
			seen[s.ID] = len(unique)
		}
		unique = append(unique, s)
	}
	return unique, nil
}

// Статистика приёма партии для JSON и gRPC.
type Report struct {
	protocol.InfoResponse
	Processed int64
	Failed    int64
}

// Подтверждение партии после commit и формирование совместимой статистики.
func (w *Writer) Write(ctx context.Context, batch string, samples []store.Sample) (Report, error) {
	start := time.Now()
	unique, err := prepare(batch, samples)
	if err != nil {
		return Report{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	outcomes := make([]store.Outcome, len(unique))
	var values []store.Sample
	var positions []int
	for i, sample := range unique {
		if sample.Reason == "assignment_unavailable" {
			outcomes[i].SampleResult = protocol.SampleResult{SampleID: sample.ID, Status: "retry", Reason: sample.Reason}
			if w.metrics != nil {
				w.metrics.RecordIngest("retry", false)
			}
			continue
		}
		if sample.Reason == "source_mismatch" || sample.Reason == "sample_id_conflict" {
			outcomes[i].SampleResult = protocol.SampleResult{SampleID: sample.ID, Status: "rejected", Reason: sample.Reason}
			if w.metrics != nil {
				w.metrics.RecordIngest("rejected", false)
			}
			continue
		}
		values = append(values, sample)
		positions = append(positions, i)
	}
	committed, err := w.commit(ctx, values)
	if err != nil {
		w.log.Error().Err(err).Msg("ingest commit failed")
	}
	for i, pos := range positions {
		if err == nil {
			outcomes[pos] = committed[i]
			continue
		}
		outcomes[pos].SampleResult = protocol.SampleResult{SampleID: unique[pos].ID, Status: "retry", Reason: "storage_unavailable"}
		if w.metrics != nil {
			w.metrics.RecordIngest("retry", false)
		}
	}
	ack := protocol.InfoResponse{Response: "success", BatchID: batch}
	var processed int
	for _, o := range outcomes {
		if o.Status == "stored" {
			processed++
		}
		if o.Status == "retry" && batch == "" {
			ack.Response = "failed"
		}
		if batch != "" {
			ack.Results = append(ack.Results, o.SampleResult)
		}
	}
	if err != nil && batch == "" {
		ack.Response = "failed"
	}
	ack.Info = fmt.Sprintf("processed: %d; failed: %d; total: %d; seconds spent: %.4f", processed, len(outcomes)-processed, len(outcomes), time.Since(start).Seconds())
	return Report{InfoResponse: ack, Processed: int64(processed), Failed: int64(len(outcomes) - processed)}, nil
}

// Отпечаток исходных полей до применения серверного времени и конфигурации.
func fingerprint(kind string, v any) [32]byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(append(append([]byte(kind), 0), b...))
}

// Подготовка измерения с общим для прямой и проксированной доставки адресом источника.
func Metric(c *cache.Config, d protocol.AgentData, hostID, itemID uint64) store.Sample {
	item, ok := c.Item(itemID)
	if itemID == 0 {
		item, ok = c.ItemByKey(d.Host, d.Key)
	}
	s := store.Sample{ID: d.SampleID, Requested: store.Address{Host: d.Host, Key: d.Key, HostID: hostID, ItemID: itemID}, Address: store.Address{HostID: hostID, ItemID: itemID}}
	if ok {
		s.Address.HostID = item.HostID
		s.Address.ItemID = item.ItemID
		h, exists := c.Host(item.HostID)
		if !exists || (hostID != 0 && hostID != item.HostID) || (d.Host != "" && d.Host != h.Name) || (d.Key != "" && d.Key != item.Key) {
			s.Reason = "source_mismatch"
		}
		if d.Host == "" {
			d.Host = h.Name
		}
		if d.Key == "" {
			d.Key = item.Key
		}
	} else {
		s.Reason = "configuration_unavailable"
	}
	s.Address.Host = d.Host
	s.Address.Key = d.Key
	if s.ID != "" && itemID == 0 && (d.Host == "" || d.Key == "") {
		s.Reason = "source_mismatch"
	}
	d.Host = ""
	d.Key = ""
	d.SampleID = ""
	s.Hash = fingerprint("metric", d)
	s.Value = model.HistoryValue{ItemID: item.ItemID, ValueType: item.ValueType, Clock: d.Clock, NS: d.NS, Value: d.Value, Severity: d.Severity, LogEventID: d.LogEventID, Source: d.Source, Timestamp: d.Timestamp}
	if s.Value.Clock == 0 {
		s.Value.Clock = time.Now().Unix()
	}
	return s
}

// Подготовка отдельной записи журнала ВМ.
func VMLog(c *cache.Config, host string, d protocol.LogEntry) store.Sample {
	s := store.Sample{ID: d.SampleID, Requested: store.Address{Host: host}, Address: store.Address{Host: host}}
	if d.Host != "" && d.Host != host {
		s.Reason = "source_mismatch"
	}
	d.Host = host
	d.SampleID = ""
	s.Hash = protocol.LogFingerprint(host, d)
	h, ok := c.HostByName(host)
	if !ok && s.Reason == "" {
		s.Reason = "configuration_unavailable"
	}
	s.Address.HostID = h.HostID
	s.Log = &model.LogEntry{HostID: h.HostID, Source: d.Source, Message: d.Message, Severity: d.Severity, Clock: d.Clock, NS: d.NS}
	if s.Log.Clock == 0 {
		s.Log.Clock = time.Now().Unix()
	}
	return s
}

// Подготовка адресованной по itemid записи импорта или локального опроса.
func LocalSample(kind, id string, v model.HistoryValue) store.Sample {
	return store.Sample{ID: id, Hash: fingerprint(kind, v), Value: v, Requested: store.Address{ItemID: v.ItemID}, Address: store.Address{ItemID: v.ItemID}}
}
