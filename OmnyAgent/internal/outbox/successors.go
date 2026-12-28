package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
)

// Older rows were written only after the current file lost its last link.
// Run under the startup write lock so concurrent opens cannot race the ALTER.
func migrateSuccessors(ctx context.Context, tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('log_successors') WHERE name='unlinked')").Scan(&exists); err != nil || exists {
		return err
	}
	_, err := tx.ExecContext(ctx, "ALTER TABLE log_successors ADD COLUMN unlinked INTEGER NOT NULL DEFAULT 1")
	return err
}

type Successors struct {
	IDs      []string
	Unlinked bool
}

// Successors returns only observations belonging to this cursor generation.
// A previous binary may have moved the cursor without knowing about them.
func (s *Store) Successors(ctx context.Context, p Position) (Successors, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var data []byte
	var result Successors
	err := s.conn.QueryRowContext(ctx, "SELECT identities, unlinked FROM log_successors WHERE source=? AND generation=?", p.Source, p.Generation).Scan(&data, &result.Unlinked)
	if errors.Is(err, sql.ErrNoRows) {
		return Successors{}, nil
	}
	if err != nil {
		return Successors{}, err
	}
	err = json.Unmarshal(data, &result.IDs)
	return result, err
}

// Rotate commits the new file and the confirmed files still ahead of it together.
func (s *Store) Rotate(ctx context.Context, from, to Position, reason string, remaining []string) error {
	if to.Generation == from.Generation || to.Offset != 0 {
		return errStale
	}
	return s.advance(ctx, from, to, sha256.Sum256(nil), reason, false, remaining)
}

// RememberSuccessors records an unlink without moving the durable boundary.
func (s *Store) RememberSuccessors(ctx context.Context, p Position, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return saveSuccessors(ctx, s.conn, p, ids, true)
}

type successorWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func saveSuccessors(ctx context.Context, db successorWriter, p Position, ids []string, unlinked bool) error {
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return requireOne(db.ExecContext(ctx, `INSERT OR REPLACE INTO log_successors(source,generation,identities,unlinked)
 SELECT source,generation,?,? FROM cursor WHERE source=? AND generation=? AND position=?`, data, unlinked, p.Source, p.Generation, p.Offset))
}
