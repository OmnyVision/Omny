// Package outbox persists measurements and log cursors in a shared SQLite database.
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
	mu           sync.Mutex // serialize transactions on the dedicated SQLite connection
	conn         *sql.Conn
	limit        int64
	lost         atomic.Uint64
	firstLoss    atomic.Int64
	sourceErrors atomic.Uint64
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
	for _, stmt := range []string{
		"PRAGMA synchronous=FULL",
		"PRAGMA busy_timeout=3000",
		"CREATE TABLE IF NOT EXISTS state (key TEXT PRIMARY KEY,value BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS log_ranges(id TEXT PRIMARY KEY,source TEXT,generation TEXT,start INTEGER,end INTEGER,UNIQUE(source,generation,start))",
		"CREATE TABLE IF NOT EXISTS skips(source TEXT,generation TEXT,start INTEGER,end INTEGER,reason TEXT,PRIMARY KEY(source,generation,start))",
		"CREATE TABLE IF NOT EXISTS attempts(id TEXT PRIMARY KEY,n INTEGER NOT NULL,due INTEGER NOT NULL)",
		`CREATE TABLE IF NOT EXISTS queue (
			seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, payload BLOB NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS cursor (
			source TEXT PRIMARY KEY, generation TEXT NOT NULL, position INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS rejected (
			id TEXT PRIMARY KEY, kind TEXT NOT NULL, payload BLOB NOT NULL, reason TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS usage (
			bucket TEXT PRIMARY KEY, bytes INTEGER NOT NULL CHECK(bytes >= 0))`,
		"INSERT OR IGNORE INTO usage VALUES ('queue',0),('rejected',0)",
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			conn.Close()
			return nil, err
		}
	}
	return &Store{conn: conn, limit: limit}, nil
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

func (s *Store) StartSource(ctx context.Context, p Position) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.ExecContext(ctx, "INSERT INTO cursor VALUES(?,?,?) ON CONFLICT(source) DO NOTHING", p.Source, p.Generation, p.Offset)
	return err
}

// ErrRecordTooLarge marks a record that cannot fit even in an empty queue.
var ErrRecordTooLarge = errors.New("record_too_large")

var errQuota = errors.New("quota exceeded")

// Bind pins all records, schedules and cursors in this database to one recipient.
// The first write obtains SQLite's write lock before inspecting legacy state.
func (s *Store) Bind(ctx context.Context, server, host string, adopt bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, err := json.Marshal([2]string{server, host})
	if err != nil {
		return err
	}
	tx, err := s.conn.BeginTx(ctx, nil)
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
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM queue) OR EXISTS(SELECT 1 FROM cursor) OR EXISTS(SELECT 1 FROM rejected) OR EXISTS(SELECT 1 FROM state WHERE key!='recipient')").Scan(&legacy); err != nil {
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
	if stored != string(owner) {
		return errors.New("queue belongs to a different recipient: use its original configuration or a separate QueueDir")
	}
	return tx.Commit()
}

func reserve(ctx context.Context, tx *sql.Tx, bucket string, size, limit int64) error {
	r, err := tx.ExecContext(ctx, "UPDATE usage SET bytes=bytes+? WHERE bucket=? AND bytes<=?", size, bucket, limit-size)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return fmt.Errorf("%s: %w", bucket, errQuota)
	}
	return err
}

// Append commits a log entry and its next offset together. A stale cursor rolls back the entry.
func (s *Store) Append(ctx context.Context, kind, id string, payload json.RawMessage, from *Position, end int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" || !json.Valid(payload) {
		return errors.New("invalid outbox entry")
	}
	if int64(len(payload)) > s.limit {
		return ErrRecordTooLarge
	}
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reserve(ctx, tx, "queue", int64(len(payload)), s.limit); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO queue(id,kind,payload) VALUES(?,?,?)", id, kind, []byte(payload)); err != nil {
		return err
	}
	if from != nil {
		if end <= from.Offset {
			return errors.New("invalid log range")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO log_ranges VALUES(?,?,?,?,?)", id, from.Source, from.Generation, from.Offset, end); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, "UPDATE cursor SET position=? WHERE source=? AND generation=? AND position=?", end, from.Source, from.Generation, from.Offset)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("log cursor changed")
		}
	}
	return tx.Commit()
}

// Reject persists a locally rejected measurement without putting it in the delivery queue.
func (s *Store) Reject(ctx context.Context, kind, id string, payload json.RawMessage, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reserve(ctx, tx, "rejected", int64(len(payload))+int64(len(reason)), s.limit); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO rejected(id,kind,payload,reason) VALUES(?,?,?,?)", id, kind, []byte(payload), reason); err != nil {
		return err
	}
	return tx.Commit()
}

type Record struct {
	ID      string
	Payload json.RawMessage
}

// Pending copies one bounded prefix and releases the read cursor before network I/O.
// budget excludes the caller's encoded request wrapper and newline.
func (s *Store) Pending(ctx context.Context, kind string, budget int) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.conn.QueryContext(ctx, "SELECT id,payload FROM queue WHERE kind=? AND NOT EXISTS (SELECT 1 FROM attempts WHERE attempts.id=queue.id AND due>?) ORDER BY seq LIMIT 256", kind, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var r Record
		var b []byte
		if err := rows.Scan(&r.ID, &b); err != nil {
			return nil, err
		}
		if len(out) > 0 {
			budget--
		}
		if len(b) > budget {
			break
		}
		budget -= len(b)
		r.Payload = b
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Apply(ctx context.Context, batch string, sent []Record, ack protocol.InfoResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if batch == "" || ack.Response != "success" || ack.BatchID != batch {
		return errors.New("invalid acknowledgment")
	}
	remaining := make(map[string]bool, len(sent))
	for _, r := range sent {
		remaining[r.ID] = true
	}
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range ack.Results {
		if !remaining[r.SampleID] {
			return errors.New("unknown or duplicate sample result")
		}
		delete(remaining, r.SampleID)
		switch r.Status {
		case "", "retry":
			continue
		case "stored":
		case "rejected":
			if r.Reason == "" {
				return errors.New("missing rejection reason")
			}
		default:
			return errors.New("unknown result status")
		}
		var size int64
		if err := tx.QueryRowContext(ctx, "SELECT length(payload) FROM queue WHERE id=?", r.SampleID).Scan(&size); err != nil {
			return err
		}
		if r.Status == "rejected" {
			err := reserve(ctx, tx, "rejected", size+int64(len(r.Reason)), s.limit)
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
				return err
			}
		}
		if r.Status == "stored" {
			if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO state VALUES('last_success',?)", time.Now().Unix()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM log_ranges WHERE id=?", r.SampleID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM attempts WHERE id=?", r.SampleID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM queue WHERE id=?", r.SampleID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE usage SET bytes=bytes-? WHERE bucket='queue'", size); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Attempt(ctx context.Context, rows []Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, `INSERT INTO attempts VALUES(?,1,?+1000) ON CONFLICT(id) DO UPDATE SET n=min(n+1,7),due=?+1000*min(60,1<<min(n,6))`, r.ID, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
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
func (s *Store) Advance(ctx context.Context, from, to Position, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, "UPDATE cursor SET generation=?,position=? WHERE source=? AND generation=? AND position=?", to.Generation, to.Offset, from.Source, from.Generation, from.Offset)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("stale source position")
	}
	if reason != "" {
		_, err = tx.ExecContext(ctx, "INSERT INTO skips VALUES(?,?,?,?,?)", from.Source, from.Generation, from.Offset, to.Offset, reason)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) MetricLost()  { s.lost.Add(1); s.firstLoss.CompareAndSwap(0, time.Now().Unix()) }
func (s *Store) SourceError() { s.sourceErrors.Add(1) }

type Status struct {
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
	err := s.conn.QueryRowContext(ctx, `SELECT (SELECT bytes FROM usage WHERE bucket='queue'),(SELECT bytes FROM usage WHERE bucket='rejected'),COALESCE((SELECT MAX(0,unixepoch()-json_extract(CAST(payload AS TEXT),'$.clock')) FROM queue ORDER BY seq LIMIT 1),0),(SELECT COUNT(*) FROM queue WHERE kind='log data'),COALESCE((SELECT value FROM state WHERE key='last_success'),0),(SELECT COUNT(*) FROM skips),COALESCE((SELECT value FROM state WHERE key='rejected_overflow'),0)`).Scan(&st.Bytes, &st.RejectedBytes, &st.Oldest, &st.Logs, &st.LastSuccess, &st.Skips, &st.RejectedOverflow)
	if err != nil {
		return st, err
	}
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
