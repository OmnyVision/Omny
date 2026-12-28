package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Successors returns only observations belonging to this cursor generation.
// A previous binary may have moved the cursor without knowing about them.
func (s *Store) Successors(ctx context.Context, p Position) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var data []byte
	err := s.conn.QueryRowContext(ctx, "SELECT identities FROM log_successors WHERE source=? AND generation=?", p.Source, p.Generation).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	if err = json.Unmarshal(data, &ids); err != nil {
		return nil, err
	}
	return ids, nil
}

// RememberSuccessors leaves the old offset, fingerprint and deferred line intact.
func (s *Store) RememberSuccessors(ctx context.Context, p Position, ids []string) error {
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return requireOne(s.conn.ExecContext(ctx, `INSERT OR REPLACE INTO log_successors(source,generation,identities)
 SELECT source,generation,? FROM cursor WHERE source=? AND generation=? AND position=?`, data, p.Source, p.Generation, p.Offset))
}
