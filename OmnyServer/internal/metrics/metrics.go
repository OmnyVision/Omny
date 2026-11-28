package metrics

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Registry хранит счётчики процесса.
type Registry struct {
	start            time.Time
	valuesProcessed  atomic.Int64
	ingestDuplicates atomic.Int64
	ingestRetries    atomic.Int64
	ingestRejected   atomic.Int64
	pollsFailed      atomic.Int64

	// Пул соединений PostgreSQL.
	poolAcquired  atomic.Int64
	poolTotal     atomic.Int64
	poolIdle      atomic.Int64
	poolMax       atomic.Int64
	poolWaitCount atomic.Int64
	poolWaitNanos atomic.Int64

	// Латентность запросов к БД.
	queryCount atomic.Int64
	queryNanos atomic.Int64

	// Применение retention.
	retentionDeleted atomic.Int64
	retentionErrors  atomic.Int64

	// Состояние гипертаблиц TimescaleDB.
	dbStatsMu sync.Mutex
	dbStats   map[string]dbStat

	// Применение retention по политикам.
	retentionByPolicyMu sync.Mutex
	retentionByPolicy   map[string]int64
}

type dbStat struct {
	totalBytes       int64
	chunks           int64
	compressedChunks int64
}

func New() *Registry {
	return &Registry{start: time.Now()}
}

// IncValuesProcessed увеличивает счётчик обработанных значений на n.
func (r *Registry) IncValuesProcessed(n int64) { r.valuesProcessed.Add(n) }

// Учёт нового commit, повтора, временного или постоянного отказа.
func (r *Registry) RecordIngest(status string, duplicate bool) {
	switch status {
	case "stored":
		if duplicate {
			r.ingestDuplicates.Add(1)
		} else {
			r.valuesProcessed.Add(1)
		}
	case "retry":
		r.ingestRetries.Add(1)
	case "rejected":
		r.ingestRejected.Add(1)
	}
}

// IncPollsFailed увеличивает счётчик неудачных опросов.
func (r *Registry) IncPollsFailed() { r.pollsFailed.Add(1) }

func (r *Registry) ValuesProcessed() int64 { return r.valuesProcessed.Load() }

func (r *Registry) PollsFailed() int64 { return r.pollsFailed.Load() }

// SetPoolStats обновляет метрики пула соединений PostgreSQL.
func (r *Registry) SetPoolStats(acquired, total, idle, max, waitCount int64, waitDuration time.Duration) {
	r.poolAcquired.Store(acquired)
	r.poolTotal.Store(total)
	r.poolIdle.Store(idle)
	r.poolMax.Store(max)
	r.poolWaitCount.Store(waitCount)
	r.poolWaitNanos.Store(int64(waitDuration))
}

// ObserveQuery фиксирует латентность одного запроса к БД.
func (r *Registry) ObserveQuery(d time.Duration) {
	r.queryCount.Add(1)
	r.queryNanos.Add(int64(d))
}

// IncRetentionDeleted увеличивает счётчик элементов, для которых применён retention.
func (r *Registry) IncRetentionDeleted(n int64) { r.retentionDeleted.Add(n) }

// IncRetentionErrors увеличивает счётчик ошибок применения retention.
func (r *Registry) IncRetentionErrors() { r.retentionErrors.Add(1) }

// SetHypertableStats обновляет метрики одной гипертаблицы TimescaleDB.
func (r *Registry) SetHypertableStats(name string, totalBytes, chunks, compressedChunks int64) {
	r.dbStatsMu.Lock()
	defer r.dbStatsMu.Unlock()
	if r.dbStats == nil {
		r.dbStats = map[string]dbStat{}
	}
	r.dbStats[name] = dbStat{totalBytes: totalBytes, chunks: chunks, compressedChunks: compressedChunks}
}

// IncRetentionDeletedForPolicy увеличивает счётчик удалённых элементов по политике.
func (r *Registry) IncRetentionDeletedForPolicy(policy string, n int64) {
	r.retentionByPolicyMu.Lock()
	defer r.retentionByPolicyMu.Unlock()
	if r.retentionByPolicy == nil {
		r.retentionByPolicy = map[string]int64{}
	}
	r.retentionByPolicy[policy] += n
}

// Handler возвращает HTTP-обработчик для /metrics.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintf(w, "omny_uptime_seconds %d\n", int64(time.Since(r.start).Seconds()))
		fmt.Fprintf(w, "omny_values_processed %d\n", r.valuesProcessed.Load())
		fmt.Fprintf(w, "omny_ingest_duplicates_total %d\n", r.ingestDuplicates.Load())
		fmt.Fprintf(w, "omny_ingest_retries_total %d\n", r.ingestRetries.Load())
		fmt.Fprintf(w, "omny_ingest_rejected_total %d\n", r.ingestRejected.Load())
		fmt.Fprintf(w, "omny_polls_failed %d\n", r.pollsFailed.Load())

		// Пул соединений PostgreSQL.
		fmt.Fprintf(w, "omny_db_pool_acquired %d\n", r.poolAcquired.Load())
		fmt.Fprintf(w, "omny_db_pool_total %d\n", r.poolTotal.Load())
		fmt.Fprintf(w, "omny_db_pool_idle %d\n", r.poolIdle.Load())
		fmt.Fprintf(w, "omny_db_pool_max %d\n", r.poolMax.Load())
		fmt.Fprintf(w, "omny_db_pool_wait_count %d\n", r.poolWaitCount.Load())
		fmt.Fprintf(w, "omny_db_pool_wait_nanos %d\n", r.poolWaitNanos.Load())

		// Латентность запросов (счётчик и суммарное время).
		fmt.Fprintf(w, "omny_db_query_count %d\n", r.queryCount.Load())
		fmt.Fprintf(w, "omny_db_query_nanos_total %d\n", r.queryNanos.Load())

		// Применение retention.
		fmt.Fprintf(w, "omny_retention_items_deleted %d\n", r.retentionDeleted.Load())
		fmt.Fprintf(w, "omny_retention_errors %d\n", r.retentionErrors.Load())

		// Гипертаблицы TimescaleDB.
		r.dbStatsMu.Lock()
		for name, s := range r.dbStats {
			fmt.Fprintf(w, "omny_hypertable_size_bytes{hypertable=%q} %d\n", name, s.totalBytes)
			fmt.Fprintf(w, "omny_hypertable_chunks{hypertable=%q} %d\n", name, s.chunks)
			fmt.Fprintf(w, "omny_hypertable_compressed_chunks{hypertable=%q} %d\n", name, s.compressedChunks)
		}
		r.dbStatsMu.Unlock()

		// Retention по политикам.
		r.retentionByPolicyMu.Lock()
		for policy, n := range r.retentionByPolicy {
			fmt.Fprintf(w, "omny_retention_items_deleted{policy=%q} %d\n", policy, n)
		}
		r.retentionByPolicyMu.Unlock()
	})
}
