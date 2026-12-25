package outbox

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"omny.dev/pkg/protocol"
)

// SQLite triggers cover writes from previous binaries as well. The queue
// owns seq and payload, attempts owns due. NULL means never attempted.
const dispatchSchema = `
CREATE TABLE dispatch(seq INTEGER PRIMARY KEY, kind TEXT NOT NULL, namespace TEXT NOT NULL, due INTEGER);
CREATE INDEX dispatch_ready ON dispatch(kind,namespace,due);
CREATE INDEX extended_logs ON queue(seq) WHERE kind='log data' AND length(id)=134 AND id GLOB 'ol1:*';

CREATE VIEW dispatch_source AS
 SELECT q.seq,q.kind,CASE
  WHEN q.kind!='log data' OR length(CAST(q.id AS BLOB))<=128 THEN ''
  WHEN length(CAST(q.id AS BLOB))=134 AND length(q.id)=134 AND substr(q.id,-64) NOT GLOB '*[^0-9a-f]*'
   THEN substr(q.id,1,70)
  ELSE 'invalid' END AS namespace, a.due
 FROM queue q LEFT JOIN attempts a ON a.id=q.id;
INSERT INTO dispatch SELECT * FROM dispatch_source;
CREATE TRIGGER dispatch_enqueue AFTER INSERT ON queue BEGIN
 INSERT INTO dispatch SELECT * FROM dispatch_source WHERE seq=NEW.seq;
 UPDATE queue_stats SET logs=logs+1 WHERE NEW.kind='log data';
END;
CREATE TRIGGER dispatch_remove AFTER DELETE ON queue BEGIN
 DELETE FROM dispatch WHERE seq=OLD.seq;
 UPDATE queue_stats SET logs=logs-1 WHERE OLD.kind='log data';
END;
CREATE TRIGGER dispatch_attempt AFTER INSERT ON attempts BEGIN
 UPDATE dispatch SET due=NEW.due WHERE seq=(SELECT seq FROM queue WHERE id=NEW.id);
END;
CREATE TRIGGER dispatch_retry AFTER UPDATE OF due ON attempts BEGIN
 UPDATE dispatch SET due=NEW.due WHERE seq=(SELECT seq FROM queue WHERE id=NEW.id);
END;
CREATE TRIGGER dispatch_reset AFTER DELETE ON attempts BEGIN
 UPDATE dispatch SET due=NULL WHERE seq=(SELECT seq FROM queue WHERE id=OLD.id);
END;
`

func initDispatch(ctx context.Context, tx *sql.Tx) error {
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='dispatch')").Scan(&installed); err != nil {
		return err
	}
	if installed {
		return nil
	}
	_, err := tx.ExecContext(ctx, dispatchSchema)
	return err
}

const batchLimit = 256

type BatchStop uint8

const (
	Exhausted BatchStop = iota
	RecordLimit
	ByteLimit
)

type Batch struct {
	Records []Record
	Stop    BatchStop
}

func (s *Store) Pending(ctx context.Context, kind string, budget int) ([]Record, error) {
	batch, err := s.selectBatch(ctx, kind, budget, "", false, time.Now)
	return batch.Records, err
}

func (s *Store) PendingLogs(ctx context.Context, budget int, prefix string) ([]Record, error) {
	batch, err := s.NextBatch(ctx, "log data", budget, prefix)
	return batch.Records, err
}

func (s *Store) NextBatch(ctx context.Context, kind string, budget int, prefix string) (Batch, error) {
	return s.selectBatch(ctx, kind, budget, prefix, kind == "log data", time.Now)
}

// HasExtendedLogs includes rows waiting for a retry deadline.
func (s *Store) HasExtendedLogs(ctx context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found bool
	err := s.conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM queue INDEXED BY extended_logs WHERE kind='log data' AND length(id)=134 AND id GLOB 'ol1:*')").Scan(&found)
	return found, err
}

// Merge sequence numbers before loading payloads. Each fresh range is
// already ordered by rowid. Only eligible retries require sorting.
const readyRange = `SELECT seq FROM dispatch WHERE kind=?1 AND namespace='' AND due IS NULL
 UNION ALL SELECT seq FROM dispatch WHERE kind=?1 AND namespace='' AND due<=?2`
const permittedRange = `
 UNION ALL SELECT seq FROM dispatch WHERE kind=?1 AND namespace=?3 AND due IS NULL
 UNION ALL SELECT seq FROM dispatch WHERE kind=?1 AND namespace=?3 AND due<=?2`

func (s *Store) selectBatch(ctx context.Context, kind string, budget int, prefix string, filter bool, now func() time.Time) (Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	selection := readyRange
	// A retry can become eligible while an earlier writer holds the lock.
	args := []any{kind, now().UnixMilli()}
	if !filter && kind == "log data" {
		// Administrative reads include all namespaces, independently of routing.
		selection = "SELECT seq FROM dispatch WHERE kind=?1 AND (due IS NULL OR due<=?2)"
	} else if filter && prefix != "" {
		if ns, ok := protocol.ParseLogID(prefix + strings.Repeat("0", 64)); ok && ns.Installation != "" {
			selection += permittedRange
			args = append(args, prefix)
		}
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT id,payload FROM queue WHERE seq IN (`+selection+` ORDER BY seq LIMIT 256) ORDER BY seq`, args...)
	if err != nil {
		return Batch{}, err
	}
	defer rows.Close()
	var batch Batch
	for rows.Next() {
		var r Record
		var b []byte
		if err := rows.Scan(&r.ID, &b); err != nil {
			return Batch{}, err
		}
		if len(batch.Records) > 0 {
			budget--
		}
		if len(b) > budget {
			if len(batch.Records) == 0 {
				return Batch{}, ErrRecordTooLarge
			}
			batch.Stop = ByteLimit
			break
		}
		budget -= len(b)
		r.Payload = b
		batch.Records = append(batch.Records, r)
	}
	if len(batch.Records) == batchLimit {
		batch.Stop = RecordLimit
	}
	if err := rows.Close(); err != nil {
		return Batch{}, err
	}
	return batch, rows.Err()
}
