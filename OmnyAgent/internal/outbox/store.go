package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"omny.dev/pkg/protocol"
)

type Store struct {
	mu                    sync.Mutex // serialize transactions on the dedicated SQLite connection
	conn                  *sql.Conn
	limit                 int64
	space                 chan struct{}
	releases, logReleases atomic.Uint64
	paused                map[string]error // last temporary admission failure per source
	lost                  atomic.Uint64
	firstLoss             atomic.Int64
	sourceErrors          atomic.Uint64
}

// Open owns a dedicated connection so SQLite's synchronous setting applies to every commit.
func Open(ctx context.Context, db *sql.DB, limit int64) (*Store, error) {
	if limit <= 0 {
		return nil, errors.New("invalid outbox quota")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if err := historySchema(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	for _, stmt := range []string{
		"PRAGMA synchronous=FULL",
		"PRAGMA busy_timeout=3000",
		"CREATE TABLE IF NOT EXISTS skip_totals(reason TEXT PRIMARY KEY,n INTEGER NOT NULL CHECK(typeof(n)='integer' AND n>0)) WITHOUT ROWID",
		"CREATE TABLE IF NOT EXISTS state (key TEXT PRIMARY KEY,value BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS log_ranges(id TEXT PRIMARY KEY,source TEXT,generation TEXT,start INTEGER,end INTEGER,UNIQUE(source,generation,start))",
		"CREATE TABLE IF NOT EXISTS skips(source TEXT,generation TEXT,start INTEGER,end INTEGER,reason TEXT,PRIMARY KEY(source,generation,start))",
		"CREATE TABLE IF NOT EXISTS attempts(id TEXT PRIMARY KEY,n INTEGER NOT NULL,due INTEGER NOT NULL)",
		`CREATE TABLE IF NOT EXISTS queue (
			seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, payload BLOB NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS cursor (
			source TEXT PRIMARY KEY, generation TEXT NOT NULL, position INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS log_successors(
            source TEXT PRIMARY KEY, generation TEXT NOT NULL, identities BLOB NOT NULL,
            unlinked INTEGER NOT NULL DEFAULT 1) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS deferred_log_time (
			source TEXT PRIMARY KEY, generation TEXT NOT NULL, position INTEGER NOT NULL,
			clock INTEGER NOT NULL, ns INTEGER NOT NULL)`,
		`CREATE TRIGGER IF NOT EXISTS clear_deferred_log_time AFTER UPDATE OF generation,position ON cursor
			BEGIN DELETE FROM deferred_log_time WHERE source=OLD.source; END`,
		`CREATE TABLE IF NOT EXISTS cursor_fingerprint(
			source TEXT PRIMARY KEY,generation TEXT NOT NULL,position INTEGER NOT NULL,
			version INTEGER NOT NULL,length INTEGER NOT NULL,digest BLOB NOT NULL) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS deferred_log_line(
			source TEXT PRIMARY KEY,generation TEXT NOT NULL,position INTEGER NOT NULL,
			length INTEGER NOT NULL,digest BLOB NOT NULL) WITHOUT ROWID`,
		`CREATE TRIGGER IF NOT EXISTS invalidate_cursor_window AFTER UPDATE OF generation,position ON cursor
			WHEN NEW.generation<>OLD.generation OR NEW.position<>OLD.position
			BEGIN DELETE FROM cursor_fingerprint WHERE source=OLD.source;
			DELETE FROM deferred_log_line WHERE source=OLD.source; END`,
		`CREATE TABLE IF NOT EXISTS rejected (
			id TEXT PRIMARY KEY, kind TEXT NOT NULL, payload BLOB NOT NULL, reason TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS usage (
			bucket TEXT PRIMARY KEY, bytes INTEGER NOT NULL CHECK(bytes >= 0))`,
		"CREATE TABLE IF NOT EXISTS queue_stats(id INTEGER PRIMARY KEY CHECK(id=1),logs INTEGER NOT NULL CHECK(logs>=0))",
		"CREATE INDEX IF NOT EXISTS rejected_reason ON rejected(reason)",
		"INSERT OR IGNORE INTO usage VALUES ('queue',0),('rejected',0)",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			conn.Close()
			return nil, err
		}
	}
	if err := initQueueState(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := migrateSkips(ctx, conn, false); err != nil {
		conn.Close()
		return nil, err
	}
	return &Store{conn: conn, limit: limit, space: make(chan struct{}, 1), paused: make(map[string]error)}, nil
}

// Reconcile from the actual payloads, including databases last used by an older agent.
func initQueueState(ctx context.Context, conn *sql.Conn) error {
	tx, err := beginWrite(ctx, conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Obtain SQLite's write lock before reading either aggregate.
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO usage VALUES ('queue_logs',0)"); err != nil {
		return err
	}
	var total, logs, count int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(length(CAST(payload AS BLOB))),0),
		coalesce(sum(length(CAST(payload AS BLOB))) FILTER (WHERE kind='log data'),0),
		count(*) FILTER (WHERE kind='log data') FROM queue`).Scan(&total, &logs, &count)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE usage SET bytes=CASE bucket WHEN 'queue' THEN ? ELSE ? END
		WHERE bucket IN ('queue','queue_logs')`, total, logs); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO queue_stats VALUES(1,?)", count); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE usage SET bytes=(
		SELECT coalesce(sum(length(CAST(payload AS BLOB))+length(CAST(reason AS BLOB))),0) FROM rejected
	) WHERE bucket='rejected'`); err != nil {
		return err
	}
	if err = migrateSuccessors(ctx, tx); err != nil {
		return err
	}
	if err = initDispatch(ctx, tx); err != nil {
		return err
	}
	return commitWrite(ctx, tx)
}

func (s *Store) logLimit() int64 {
	return s.limit - (1 + (s.limit-1)/4)
}

func (s *Store) Close() error { return s.conn.Close() }

type Position struct {
	Source, Generation string
	Offset             int64
}

func (s *Store) Position(ctx context.Context, source string) (Position, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Position{Source: source}
	err := s.conn.QueryRowContext(ctx, "SELECT generation,position FROM cursor WHERE source=?", source).Scan(&p.Generation, &p.Offset)
	return p, err
}

// ErrRecordTooLarge marks a record that cannot fit even in an empty queue.
var ErrRecordTooLarge = errors.New("record_too_large")

var (
	ErrLogQuota   = errors.New("log_quota")
	ErrQueueQuota = errors.New("queue_quota")
	errQuota      = errors.New("rejected quota exceeded")
)

// Bind pins all records, schedules and cursors in this database to one recipient.
// The first write obtains SQLite's write lock before inspecting legacy state.
func (s *Store) Bind(ctx context.Context, server, host string, adopt bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, err := json.Marshal([2]string{server, host})
	if err != nil {
		return err
	}
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO state(key,value) VALUES('recipient',?)", owner)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 && !adopt {
		var legacy bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM queue) OR EXISTS(SELECT 1 FROM cursor) OR EXISTS(SELECT 1 FROM rejected) OR EXISTS(SELECT 1 FROM skips) OR EXISTS(SELECT 1 FROM skip_totals) OR EXISTS(SELECT 1 FROM state WHERE key!='recipient')").Scan(&legacy); err != nil {
			return err
		}
		if legacy {
			return errors.New("legacy queue has no recipient: verify its original ServerActive and Hostname before using -adopt-legacy-queue")
		}
	}
	var stored string
	if err := tx.QueryRowContext(ctx, "SELECT value FROM state WHERE key='recipient'").Scan(&stored); err != nil {
		return err
	}
	if stored != string(owner) && stored != "ol1:"+string(owner) {
		return errors.New("queue belongs to a different recipient: use its original configuration or a separate QueueDir")
	}
	if err := commitWrite(ctx, tx); err != nil {
		return err
	}
	return migrateSkips(ctx, s.conn, true)
}

func reserve(ctx context.Context, tx *sql.Tx, bucket string, size, limit int64, full error) error {
	r, err := tx.ExecContext(ctx, "UPDATE usage SET bytes=bytes+? WHERE bucket=? AND bytes<=?", size, bucket, limit-size)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		var bytes int64
		if err := tx.QueryRowContext(ctx, "SELECT bytes FROM usage WHERE bucket=?", bucket).Scan(&bytes); err != nil {
			return fmt.Errorf("read usage bucket %s: %w", bucket, err)
		}
		return full
	}
	return err
}

// Append commits a log entry and its next offset together. A stale cursor rolls back the entry.
func (s *Store) Append(ctx context.Context, kind, id string, payload json.RawMessage, line *LogBoundary, end int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" || !json.Valid(payload) {
		return errors.New("invalid outbox entry")
	}
	size := int64(len(payload))
	if size > s.limit || (kind == "log data" && size > s.logLimit()) {
		return ErrRecordTooLarge
	}
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reserve(ctx, tx, "queue", size, s.limit, ErrQueueQuota); err != nil {
		return err
	}
	if kind == "log data" {
		if err := reserve(ctx, tx, "queue_logs", size, s.logLimit(), ErrLogQuota); err != nil {
			return err
		}
	}
	// v0.2.0 checks the exact JSON binding before it can read or deliver
	// anything. Upgrade it atomically with the first extended log and keep
	// the fence even when a later replay empties the queue.
	if ns, ok := protocol.ParseLogID(id); ok && ns.Installation != "" {
		var entry protocol.LogEntry
		if kind != "log data" || json.Unmarshal(payload, &entry) != nil || entry.SampleID != id {
			return errors.New("invalid extended log")
		}
		var recipient string
		if err := tx.QueryRowContext(ctx, "SELECT value FROM state WHERE key='recipient'").Scan(&recipient); err != nil {
			return err
		}
		if len(recipient) > 0 && recipient[0] == '[' {
			if _, err := tx.ExecContext(ctx, "UPDATE state SET value=? WHERE key='recipient'", "ol1:"+recipient); err != nil {
				return err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO queue(id,kind,payload) VALUES(?,?,?)", id, kind, []byte(payload)); err != nil {
		return err
	}
	if line != nil {
		from := line.From
		if kind != "log data" || end <= from.Offset {
			return errors.New("invalid log range")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO log_ranges VALUES(?,?,?,?,?)", id, from.Source, from.Generation, from.Offset, end); err != nil {
			return err
		}
		if err := moveCursor(ctx, tx, from, line.At(end), line.Window); err != nil {
			return err
		}
	}
	return commitWrite(ctx, tx)
}

// Reject persists a locally rejected measurement without putting it in the delivery queue.
func (s *Store) Reject(ctx context.Context, kind, id string, payload json.RawMessage, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reserve(ctx, tx, "rejected", int64(len(payload))+int64(len(reason)), s.limit, errQuota); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO rejected(id,kind,payload,reason) VALUES(?,?,?,?)", id, kind, []byte(payload), reason); err != nil {
		return err
	}
	return commitWrite(ctx, tx)
}

type Record struct {
	ID      string
	Payload json.RawMessage
}

func (s *Store) Apply(ctx context.Context, batch string, sent []Record, ack protocol.InfoResponse) error {
	_, err := s.ApplyResults(ctx, batch, sent, ack)
	return err
}

// ApplyResults reports only terminal removals committed by this transaction.
func (s *Store) ApplyResults(ctx context.Context, batch string, sent []Record, ack protocol.InfoResponse) (int, error) {
	s.mu.Lock()
	notify := false
	defer func() {
		s.mu.Unlock()
		if notify {
			select {
			case s.space <- struct{}{}:
			default:
			}
		}
	}()
	if batch == "" || ack.Response != "success" || ack.BatchID != batch {
		return 0, errors.New("invalid acknowledgment")
	}
	remaining := make(map[string]bool, len(sent))
	for _, r := range sent {
		remaining[r.ID] = true
	}
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	removed := 0
	stored, logs := false, false
	for _, r := range ack.Results {
		if !remaining[r.SampleID] {
			return 0, errors.New("unknown or duplicate sample result")
		}
		delete(remaining, r.SampleID)
		switch r.Status {
		case "", "retry":
			continue
		case "stored":
		case "rejected":
			if r.Reason == "" {
				return 0, errors.New("missing rejection reason")
			}
		default:
			return 0, errors.New("unknown result status")
		}
		var size int64
		var kind string
		if err := tx.QueryRowContext(ctx, "SELECT kind,length(CAST(payload AS BLOB)) FROM queue WHERE id=?", r.SampleID).Scan(&kind, &size); err != nil {
			return 0, err
		}
		if r.Status == "rejected" {
			err := reserve(ctx, tx, "rejected", size+int64(len(r.Reason)), s.limit, errQuota)
			switch {
			case err == nil:
				_, err = tx.ExecContext(ctx, "INSERT INTO rejected SELECT id,kind,payload,? FROM queue WHERE id=?", r.Reason, r.SampleID)
			case errors.Is(err, errQuota):
				_, err = tx.ExecContext(ctx, "INSERT INTO state(key,value) VALUES('rejected_overflow',1) ON CONFLICT(key) DO UPDATE SET value=value+1")
				if err == nil {
					_, err = tx.ExecContext(ctx, "DELETE FROM log_ranges WHERE id=?", r.SampleID)
				}
			}
			if err != nil {
				return 0, err
			}
		}
		if r.Status == "stored" {
			stored = true
			if _, err := tx.ExecContext(ctx, "DELETE FROM log_ranges WHERE id=?", r.SampleID); err != nil {
				return 0, err
			}
		}
		if err := requireOne(tx.ExecContext(ctx, "DELETE FROM queue WHERE id=?", r.SampleID)); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM attempts WHERE id=?", r.SampleID); err != nil {
			return 0, err
		}
		result, err := tx.ExecContext(ctx, `UPDATE usage SET bytes=bytes-?
			WHERE bucket='queue' OR (bucket='queue_logs' AND ?='log data')`, size, kind)
		if err != nil {
			return 0, err
		}
		expected := int64(1)
		if kind == "log data" {
			expected = 2
			logs = true
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n != expected {
			return 0, errors.New("missing outbox usage bucket")
		}
		removed++
	}
	if stored {
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO state VALUES('last_success',?)", time.Now().Unix()); err != nil {
			return 0, err
		}
	}
	if err := commitWrite(ctx, tx); err != nil {
		return 0, err
	}
	if removed > 0 {
		if logs {
			s.logReleases.Add(1)
		}
		s.releases.Add(1)
		notify = true
	}
	return removed, nil
}

// SpaceAvailable coalesces committed releases for the single log collector.
// The channel stays open for the lifetime of the store.
func (s *Store) SpaceAvailable() <-chan struct{} { return s.space }

type Releases struct{ Queue, Logs uint64 }

func (s *Store) Releases() Releases {
	return Releases{Queue: s.releases.Load(), Logs: s.logReleases.Load()}
}

func (s *Store) Attempt(ctx context.Context, rows []Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO attempts VALUES(?,1,?+1000) ON CONFLICT(id) DO UPDATE SET n=min(n+1,7),due=?+1000*min(60,1<<min(n,6))`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().UnixMilli()
	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, r.ID, now, now); err != nil {
			return err
		}
	}
	return commitWrite(ctx, tx)
}
func (s *Store) Save(ctx context.Context, key string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.ExecContext(ctx, "INSERT OR REPLACE INTO state VALUES(?,?)", key, b)
	return err
}
func (s *Store) Saved(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b []byte
	err := s.conn.QueryRowContext(ctx, "SELECT value FROM state WHERE key=?", key).Scan(&b)
	return b, err
}

// Advance records a skipped byte range or a generation change atomically with its diagnostic.
func (s *Store) Advance(ctx context.Context, from, to Position, window Digest, reason string) error {
	return s.advance(ctx, from, to, window, reason, false, nil)
}

// Rewrite changes the logical generation on the same pinned file.
func (s *Store) Rewrite(ctx context.Context, from, to Position, window Digest, reason string) error {
	return s.advance(ctx, from, to, window, reason, true, nil)
}

func (s *Store) advance(ctx context.Context, from, to Position, window Digest, reason string, rewrite bool, remaining []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = moveCursor(ctx, tx, from, to, window); err != nil {
		return err
	}
	end := to.Offset
	if from.Generation != to.Generation {
		end = from.Offset
		switch {
		case rewrite:
			_, err = tx.ExecContext(ctx, "UPDATE log_successors SET generation=? WHERE source=? AND generation=?", to.Generation, from.Source, from.Generation)
		case len(remaining) > 0:
			err = saveSuccessors(ctx, tx, to, remaining, false)
		default:
			_, err = tx.ExecContext(ctx, "DELETE FROM log_successors WHERE source=?", from.Source)
		}
		if err != nil {
			return err
		}
	}
	if reason != "" {
		err = requireOne(tx.ExecContext(ctx, "INSERT INTO skips VALUES(?,?,?,?,?)", from.Source, from.Generation, from.Offset, end, reason))
		if err != nil {
			return err
		}
	}
	return commitWrite(ctx, tx)
}

func (s *Store) MetricLost()  { s.lost.Add(1); s.firstLoss.CompareAndSwap(0, time.Now().Unix()) }
func (s *Store) SourceError() { s.sourceErrors.Add(1) }

// SetLogPause tracks only sources currently blocked on admission, without exposing file paths.
func (s *Store) SetLogPause(source string, reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reason == nil {
		delete(s.paused, source)
	} else {
		s.paused[source] = reason
	}
}

type Status struct {
	QueueLimit       int64            `json:"queue_limit_bytes"`
	MetricReserve    int64            `json:"metric_reserve_bytes"`
	LogLimit         int64            `json:"log_limit_bytes"`
	LogBytes         int64            `json:"pending_log_bytes"`
	MetricBytes      int64            `json:"pending_metric_bytes"`
	PausedSources    int              `json:"paused_log_sources"`
	PauseReason      string           `json:"log_pause_reason"`
	OverQueueLimit   bool             `json:"over_queue_limit"`
	OverLogLimit     bool             `json:"over_log_limit"`
	Bytes            int64            `json:"pending_bytes"`
	RejectedOverflow int64            `json:"rejected_overflow"`
	RejectedBytes    int64            `json:"rejected_bytes"`
	Oldest           int64            `json:"oldest_age_sec"`
	Logs             int64            `json:"pending_logs"`
	LastSuccess      int64            `json:"last_success"`
	Lost             uint64           `json:"lost_measurements"`
	FirstLoss        int64            `json:"first_loss"`
	SourceErrors     uint64           `json:"source_errors"`
	Skips            int64            `json:"skipped_ranges"`
	Rejected         map[string]int64 `json:"rejected_by_reason"`
}

func (s *Store) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Lost: s.lost.Load(), FirstLoss: s.firstLoss.Load(), SourceErrors: s.sourceErrors.Load(), Rejected: map[string]int64{}}
	st.QueueLimit, st.LogLimit = s.limit, s.logLimit()
	st.MetricReserve = st.QueueLimit - st.LogLimit
	st.PausedSources = len(s.paused)
	for _, reason := range s.paused {
		st.PauseReason = reason.Error()
		if reason == ErrQueueQuota {
			break // Total quota takes precedence if different sources hit both limits.
		}
	}
	err := s.conn.QueryRowContext(ctx, `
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
			COALESCE((SELECT value FROM state WHERE key='rejected_overflow'),0) AS rejected_overflow
	`, historyVersion).Scan(
		&st.LogBytes,
		&st.Bytes,
		&st.RejectedBytes,
		&st.Oldest,
		&st.Logs,
		&st.LastSuccess,
		&st.Skips,
		&st.RejectedOverflow,
	)
	if err != nil {
		return st, err
	}
	st.MetricBytes = st.Bytes - st.LogBytes
	st.OverLogLimit = st.LogBytes > st.LogLimit
	st.OverQueueLimit = st.Bytes > st.QueueLimit
	rows, err := s.conn.QueryContext(ctx, "SELECT reason,count(*) FROM rejected GROUP BY reason")
	if err != nil {
		return st, err
	}
	defer rows.Close()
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
