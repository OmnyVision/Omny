package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"omny.dev/pkg/protocol"
)

// A single token serializes the pinned connection. Sampling can wait in
// line with writers without polling or leaving a waiter after its deadline.
type connectionGate chan struct{}

func (g connectionGate) Lock()   { g <- struct{}{} }
func (g connectionGate) Unlock() { <-g }

type Store struct {
	mu                                 connectionGate
	statusQuery                        *sql.Stmt
	conn                               *sql.Conn
	limit                              int64
	space                              chan struct{}
	releases, logReleases              atomic.Uint64
	events                             processEvents
	latency, metricLatency, logLatency *int64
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
	query, err := conn.PrepareContext(ctx, statusSQL)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return &Store{mu: make(connectionGate, 1), conn: conn, statusQuery: query, limit: limit, space: make(chan struct{}, 1)}, nil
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
	var total, logs, count, metrics int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(length(CAST(payload AS BLOB))),0),
		coalesce(sum(length(CAST(payload AS BLOB))) FILTER (WHERE kind='log data'),0),
		count(*) FILTER (WHERE kind='log data'),count(*) FILTER (WHERE kind='agent data') FROM queue`).Scan(&total, &logs, &count, &metrics)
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
	if err = initDiagnostics(ctx, tx, metrics); err != nil {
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

func (s *Store) Close() error { return errors.Join(s.statusQuery.Close(), s.conn.Close()) }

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
	ErrInvalidACK = errors.New("invalid acknowledgment")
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
	return s.ApplyDelivery(ctx, batch, sent, ack, time.Time{})
}

// ApplyDelivery publishes exchange latency only after the terminal rows commit.
func (s *Store) ApplyDelivery(ctx context.Context, batch string, sent []Record, ack protocol.InfoResponse, started time.Time) (int, error) {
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
		return 0, ErrInvalidACK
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
	var stored, logs, metricACK, logACK bool
	for _, r := range ack.Results {
		if !remaining[r.SampleID] {
			return 0, fmt.Errorf("%w: unknown or duplicate sample result", ErrInvalidACK)
		}
		delete(remaining, r.SampleID)
		switch r.Status {
		case "", "retry":
			continue
		case "stored":
		case "rejected":
			if r.Reason == "" {
				return 0, fmt.Errorf("%w: missing rejection reason", ErrInvalidACK)
			}
		default:
			return 0, fmt.Errorf("%w: unknown result status", ErrInvalidACK)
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
			metricACK = metricACK || kind == "agent data"
			logACK = logACK || kind == "log data"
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
		now := time.Now().Unix()
		for _, key := range []struct {
			name   string
			update bool
		}{
			{"last_success", true}, {"last_success_metrics", metricACK}, {"last_success_logs", logACK},
		} {
			if key.update {
				if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO state(key,value) VALUES(?,?)", key.name, now); err != nil {
					return 0, err
				}
			}
		}
	}
	if err := commitWrite(ctx, tx); err != nil {
		return 0, err
	}
	if stored && !started.IsZero() {
		ms := max(0, time.Since(started).Milliseconds())
		s.latency = &ms
		if metricACK {
			s.metricLatency = &ms
		}
		if logACK {
			s.logLatency = &ms
		}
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
