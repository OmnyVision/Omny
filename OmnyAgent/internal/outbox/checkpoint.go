package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

const WindowSize = 128

type Digest = [sha256.Size]byte

// LogBoundary binds the raw end window to the cursor that admitted the line.
type LogBoundary struct {
	From   Position
	Window Digest
}

func (r LogBoundary) At(end int64) Position {
	p := r.From
	p.Offset = end
	return p
}

var errStale = errors.New("stale source position")

func requireOne(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errStale
	}
	return nil
}

// A missing match is a legacy cursor, including cursors moved during rollback.
func (s *Store) Checkpoint(ctx context.Context, source string) (Position, *Digest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Position{Source: source}
	var version, length sql.NullInt64
	var digest []byte
	var storage string
	err := s.conn.QueryRowContext(ctx, `SELECT c.generation,c.position,f.version,f.length,f.digest,typeof(f.digest)
        FROM cursor c LEFT JOIN cursor_fingerprint f USING(source,generation,position) WHERE c.source=?`, source).Scan(&p.Generation, &p.Offset, &version, &length, &digest, &storage)
	if err != nil {
		return p, nil, err
	}
	if p.Offset < 0 {
		return p, nil, errors.New("invalid log cursor offset")
	}
	if !version.Valid {
		return p, nil, nil
	}
	if version.Int64 != 1 || length.Int64 != min(p.Offset, WindowSize) || storage != "blob" || len(digest) != sha256.Size {
		return p, nil, errors.New("invalid cursor fingerprint")
	}
	d := Digest(digest)
	if p.Offset == 0 && d != sha256.Sum256(nil) {
		return p, nil, errors.New("invalid empty cursor fingerprint")
	}
	return p, &d, nil
}

func saveWindow(ctx context.Context, tx *sql.Tx, p Position, digest Digest) error {
	return requireOne(tx.ExecContext(ctx, `INSERT OR REPLACE INTO cursor_fingerprint(source,generation,position,version,length,digest)
        VALUES(?,?,?,1,?,?)`, p.Source, p.Generation, p.Offset, min(p.Offset, WindowSize), digest[:]))
}

// Initialize a new source or attach a baseline without firing cursor update triggers.
func (s *Store) Initialize(ctx context.Context, p Position, digest Digest, fresh bool) error {
	if p.Offset < 0 || p.Offset == 0 && digest != sha256.Sum256(nil) {
		return errors.New("invalid initial log window")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if fresh {
		if err = requireOne(tx.ExecContext(ctx, `INSERT INTO cursor(source,generation,position)
        VALUES(?,?,?) ON CONFLICT(source) DO NOTHING`, p.Source, p.Generation, p.Offset)); err != nil {
			return err
		}
		err = saveWindow(ctx, tx, p, digest)
	} else {
		err = requireOne(tx.ExecContext(ctx, `INSERT OR REPLACE INTO cursor_fingerprint(source,generation,position,version,length,digest)
        SELECT source,generation,position,1,?,? FROM cursor WHERE source=? AND generation=? AND position=?
        AND NOT EXISTS(SELECT 1 FROM cursor_fingerprint f WHERE f.source=cursor.source
            AND f.generation=cursor.generation AND f.position=cursor.position)`,
			min(p.Offset, WindowSize), digest[:], p.Source, p.Generation, p.Offset))
	}
	if err != nil {
		return err
	}
	return commitWrite(ctx, tx)
}

func moveCursor(ctx context.Context, tx *sql.Tx, from, to Position, window Digest) error {
	sameGeneration := from.Generation == to.Generation
	if from.Source != to.Source || to.Offset < 0 || (sameGeneration && to.Offset <= from.Offset) {
		return errStale
	}
	// A generation may retain its offset only when the committed window is unchanged.
	if !sameGeneration && to.Offset != 0 {
		if to.Offset != from.Offset {
			return errStale
		}
		var matches bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cursor_fingerprint
            WHERE source=? AND generation=? AND position=?
              AND version=1 AND length=? AND digest=?)`,
			from.Source, from.Generation, from.Offset, min(from.Offset, WindowSize), window[:]).Scan(&matches); err != nil {
			return err
		}
		if !matches {
			return errStale
		}
	}
	if err := requireOne(tx.ExecContext(ctx, `UPDATE cursor SET generation=?,position=?
        WHERE source=? AND generation=? AND position=?`, to.Generation, to.Offset, from.Source, from.Generation, from.Offset)); err != nil {
		return err
	}
	return saveWindow(ctx, tx, to, window)
}

type Observation struct {
	Time   time.Time
	Length int64
	Digest Digest
}

func (s *Store) Deferred(ctx context.Context, p Position) (Observation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var o Observation
	var sec, ns int64
	var digest []byte
	var kind string
	err := s.conn.QueryRowContext(ctx, `SELECT d.clock,d.ns,coalesce(f.length,0),f.digest,typeof(f.digest)
        FROM deferred_log_time d LEFT JOIN deferred_log_line f USING(source,generation,position)
        WHERE d.source=? AND d.generation=? AND d.position=?`, p.Source, p.Generation, p.Offset).Scan(&sec, &ns, &o.Length, &digest, &kind)
	if err != nil {
		return o, err
	}
	if kind != "null" {
		if kind != "blob" || o.Length < 1 || o.Length > 65538 || len(digest) != sha256.Size {
			return o, errors.New("invalid deferred log fingerprint")
		}
		o.Digest = Digest(digest)
	}
	o.Time = time.Unix(sec, ns)
	return o, nil
}

func (s *Store) RememberLogTime(ctx context.Context, p Position, o Observation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := beginWrite(ctx, s.conn)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = requireOne(tx.ExecContext(ctx, `INSERT OR REPLACE INTO deferred_log_time(source,generation,position,clock,ns)
        SELECT source,generation,position,?,? FROM cursor WHERE source=? AND generation=? AND position=?`, o.Time.Unix(), o.Time.Nanosecond(), p.Source, p.Generation, p.Offset)); err != nil {
		return err
	}
	if err = requireOne(tx.ExecContext(ctx, "INSERT OR REPLACE INTO deferred_log_line(source,generation,position,length,digest) VALUES(?,?,?,?,?)", p.Source, p.Generation, p.Offset, o.Length, o.Digest[:])); err != nil {
		return err
	}
	return commitWrite(ctx, tx)
}
