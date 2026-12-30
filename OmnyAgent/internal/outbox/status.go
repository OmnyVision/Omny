package outbox

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

type Status struct {
	Metrics, LogStream           Stream           `json:"-"`
	Latency                      *int64           `json:"-"`
	Loss, SourceFailure, LogSkip Incident         `json:"-"`
	PauseSince                   time.Time        `json:"-"`
	QueueLimit                   int64            `json:"queue_limit_bytes"`
	MetricReserve                int64            `json:"metric_reserve_bytes"`
	LogLimit                     int64            `json:"log_limit_bytes"`
	LogBytes                     int64            `json:"pending_log_bytes"`
	MetricBytes                  int64            `json:"pending_metric_bytes"`
	PausedSources                int              `json:"paused_log_sources"`
	PauseReason                  string           `json:"log_pause_reason"`
	OverQueueLimit               bool             `json:"over_queue_limit"`
	OverLogLimit                 bool             `json:"over_log_limit"`
	Bytes                        int64            `json:"pending_bytes"`
	RejectedOverflow             int64            `json:"rejected_overflow"`
	RejectedBytes                int64            `json:"rejected_bytes"`
	Oldest                       int64            `json:"oldest_age_sec"`
	Logs                         int64            `json:"pending_logs"`
	LastSuccess                  int64            `json:"last_success"`
	Lost                         uint64           `json:"lost_measurements"`
	FirstLoss                    int64            `json:"first_loss"`
	SourceErrors                 uint64           `json:"source_errors"`
	Skips                        int64            `json:"skipped_ranges"`
	Rejected                     map[string]int64 `json:"rejected_by_reason"`
}

const statusSQL = `
		SELECT
			(SELECT bytes FROM usage WHERE bucket='queue_logs') AS pending_log_bytes,
			(SELECT bytes FROM usage WHERE bucket='queue') AS pending_bytes,
			(SELECT bytes FROM usage WHERE bucket='rejected') AS rejected_bytes,
			COALESCE((SELECT MAX(0,unixepoch()-json_extract(CAST(payload AS TEXT),'$.clock'))
			          FROM queue ORDER BY seq LIMIT 1),0) AS oldest_age_sec,
			(SELECT logs FROM queue_stats WHERE id=1) AS pending_logs,
			COALESCE((SELECT value FROM state WHERE key='last_success'),0) AS last_success,
			(SELECT coalesce(sum(n),0) FROM skip_totals) +
			CASE WHEN (SELECT user_version FROM pragma_user_version)<? THEN (SELECT count(*) FROM skips) ELSE 0 END AS skipped_ranges,
			COALESCE((SELECT value FROM state WHERE key='rejected_overflow'),0) AS rejected_overflow,
			(SELECT metrics FROM metric_stats WHERE id=1),
			(SELECT value FROM state WHERE key='last_success_metrics'),
			(SELECT value FROM state WHERE key='last_success_logs'),
			coalesce(m.id,''), coalesce(l.id,''),
			CASE WHEN m.id IS NULL THEN 0 WHEN json_type(CAST(m.payload AS TEXT),'$.clock')='integer'
			     THEN max(0,unixepoch()-json_extract(CAST(m.payload AS TEXT),'$.clock')) END,
			CASE WHEN l.id IS NULL THEN 0 WHEN json_type(CAST(l.payload AS TEXT),'$.clock')='integer'
			     THEN max(0,unixepoch()-json_extract(CAST(l.payload AS TEXT),'$.clock')) END
		FROM (SELECT 1)
		LEFT JOIN queue m ON m.seq=(SELECT seq FROM queue WHERE kind='agent data' ORDER BY seq LIMIT 1)
		LEFT JOIN queue l ON l.seq=(SELECT seq FROM queue WHERE kind='log data' ORDER BY seq LIMIT 1)`

func (s *Store) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readStatus(ctx)
}

func (s *Store) readStatus(ctx context.Context) (Status, error) {
	st := Status{Rejected: map[string]int64{}, Latency: s.latency}
	st.Metrics.Latency = s.metricLatency
	st.LogStream.Latency = s.logLatency
	st.QueueLimit, st.LogLimit = s.limit, s.logLimit()
	st.MetricReserve = st.QueueLimit - st.LogLimit
	s.Live(&st)
	err := s.statusQuery.QueryRowContext(ctx, historyVersion).Scan(
		&st.LogBytes,
		&st.Bytes,
		&st.RejectedBytes,
		&st.Oldest,
		&st.Logs,
		&st.LastSuccess,
		&st.Skips,
		&st.RejectedOverflow, &st.Metrics.Count, &st.Metrics.ACK, &st.LogStream.ACK,
		&st.Metrics.Head, &st.LogStream.Head, &st.Metrics.Age, &st.LogStream.Age,
	)
	if err != nil {
		return st, err
	}
	st.MetricBytes = st.Bytes - st.LogBytes
	st.Metrics.Bytes = st.MetricBytes
	st.LogStream.Count, st.LogStream.Bytes = st.Logs, st.LogBytes
	st.OverLogLimit = st.LogBytes > st.LogLimit
	st.OverQueueLimit = st.Bytes > st.QueueLimit
	rows, err := s.conn.QueryContext(ctx, "SELECT reason,count(*) FROM rejected GROUP BY reason")
	if err != nil {
		return st, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var reason string
		var n int64
		if err := rows.Scan(&reason, &n); err != nil {
			return st, err
		}
		st.Rejected[reason] = n
	}
	return st, rows.Err()
}

// Keep queue_stats compatible with positional writes from older binaries.
func initDiagnostics(ctx context.Context, tx *sql.Tx, count int64) error {
	_, err := tx.ExecContext(ctx, `
 CREATE INDEX IF NOT EXISTS queue_kind_seq ON queue(kind,seq);
 CREATE TABLE IF NOT EXISTS metric_stats(id INTEGER PRIMARY KEY CHECK(id=1),metrics INTEGER NOT NULL CHECK(metrics>=0));
 CREATE TRIGGER IF NOT EXISTS metric_enqueue AFTER INSERT ON queue WHEN NEW.kind='agent data'
 BEGIN UPDATE metric_stats SET metrics=metrics+1 WHERE id=1; END;
 CREATE TRIGGER IF NOT EXISTS metric_remove AFTER DELETE ON queue WHEN OLD.kind='agent data'
 BEGIN UPDATE metric_stats SET metrics=metrics-1 WHERE id=1; END;`)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO metric_stats(id,metrics) VALUES(1,?)", count)
	return err
}

type Stream struct {
	Count, Bytes      int64
	Head              string
	Age, ACK, Latency *int64
}

// Sample is for the single periodic reader. The connection is pinned, so
// restore the writer's busy handler before releasing it even on cancellation.
func (s *Store) Sample(ctx context.Context) (st Status, err error) {
	select {
	case s.mu <- struct{}{}:
	case <-ctx.Done():
		return st, ctx.Err()
	}
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return st, err
	}
	cleanup := context.WithoutCancel(ctx)
	if _, err = s.conn.ExecContext(cleanup, "PRAGMA busy_timeout=40"); err != nil {
		return st, err
	}
	defer func() {
		_, reset := s.conn.ExecContext(cleanup, "PRAGMA busy_timeout=3000")
		err = errors.Join(err, reset)
	}()
	return s.readStatus(ctx)
}

type Incident struct {
	Reason      string
	Since, Last time.Time
}

const LossWindow = time.Minute

func (i *Incident) record(reason string) {
	now := time.Now()
	if i.Last.IsZero() || now.Sub(i.Last) >= LossWindow {
		i.Since = now
	}
	i.Last, i.Reason = now, reason
}

type processEvents struct {
	mu                           sync.Mutex
	lost, sourceErrors           uint64
	firstLoss                    int64
	loss, sourceFailure, logSkip Incident
	paused                       map[string]Incident
}

func (s *Store) MetricLost() { s.MetricLostFor(nil) }
func (s *Store) MetricLostFor(cause error) {
	reason := "measurement_lost"
	switch {
	case errors.Is(cause, ErrQueueQuota):
		reason = "queue_quota"
	case errors.Is(cause, ErrRecordTooLarge):
		reason = "record_too_large"
	}
	e := &s.events
	e.mu.Lock()
	defer e.mu.Unlock()
	e.loss.record(reason)
	if e.lost == 0 {
		e.firstLoss = e.loss.Last.Unix()
	}
	e.lost++
}
func (s *Store) SourceError() {
	e := &s.events
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sourceErrors++
	e.sourceFailure.record("source_error")
}
func (s *Store) OversizedLog() {
	e := &s.events
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logSkip.record("record_too_large")
}

func (s *Store) SetLogPause(source string, reason error) {
	e := &s.events
	e.mu.Lock()
	defer e.mu.Unlock()
	if reason == nil {
		delete(e.paused, source)
		return
	}
	if e.paused == nil {
		e.paused = make(map[string]Incident)
	}
	p := e.paused[source]
	if p.Since.IsZero() {
		p.Since = time.Now()
	}
	p.Reason = "log_quota"
	if reason == ErrQueueQuota {
		p.Reason = "queue_quota"
	}
	e.paused[source] = p
}

// Live overlays process-local observations on a private copy of a snapshot.
func (s *Store) Live(st *Status) {
	e := &s.events
	e.mu.Lock()
	defer e.mu.Unlock()
	st.Lost, st.FirstLoss, st.Loss = e.lost, e.firstLoss, e.loss
	st.SourceErrors, st.SourceFailure, st.LogSkip = e.sourceErrors, e.sourceFailure, e.logSkip
	st.PausedSources, st.PauseReason, st.PauseSince = len(e.paused), "", time.Time{}
	for _, p := range e.paused {
		if st.PauseSince.IsZero() || p.Since.Before(st.PauseSince) {
			st.PauseSince = p.Since
		}
		if st.PauseReason == "" || p.Reason == "queue_quota" {
			st.PauseReason = p.Reason
		}
	}
}
