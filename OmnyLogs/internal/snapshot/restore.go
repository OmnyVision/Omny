package snapshot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"omny.dev/proto/access"
)

// The directory belongs to a single replica, outside database backups.
// Bind its witness to both the local TLS identity and the installation permit.
type witness struct {
	dir, permit string
	key         []byte
}

func (r *Reader) Enable(dir, permit, control string, credentials ...string) error {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return errors.New("private LOGS_STATE_DIR required")
	}
	h := sha256.New()
	h.Write([]byte("logs-witness-v1/" + permit + "/" + control))
	for _, path := range credentials {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		h.Write(sum[:])
	}
	r.disk = &witness{dir, permit, h.Sum(nil)}
	return nil
}

func (w *witness) path() string { return filepath.Join(w.dir, "access.v1") }
func (w *witness) sync() error {
	dir, err := os.Open(w.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (w *witness) invalidate() error {
	if err := os.Remove(w.path()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return w.sync()
}
func (w *witness) save(l *lease, image []byte) error {
	body := binary.BigEndian.AppendUint64(nil, uint64(l.confirmed.UnixMilli()))
	body = binary.BigEndian.AppendUint64(body, uint64(l.until.UnixMilli()))
	body = append(body, image...)
	mac := hmac.New(sha256.New, w.key)
	mac.Write(body)
	f, err := os.CreateTemp(w.dir, ".lease-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(mac.Sum(body))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), w.path()); err != nil {
		return err
	}
	return w.sync()
}
func (w *witness) load() (*lease, error) {
	f, err := os.Open(w.path())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = access.MaxBytes + 16 + sha256.Size
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > limit {
		return nil, errFence
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) <= 48 || len(data) > limit {
		return nil, errFence
	}
	body := data[:len(data)-sha256.Size]
	mac := hmac.New(sha256.New, w.key)
	mac.Write(body)
	if !hmac.Equal(data[len(body):], mac.Sum(nil)) {
		return nil, errFence
	}
	frames, err := access.Decode(body[16:])
	if err != nil {
		return nil, err
	}
	idx, err := makeIndex(frames)
	if err != nil {
		return nil, err
	}
	l := &lease{index: idx, head: frames[0].Header, generation: frames[0].Generation,
		confirmed: time.UnixMilli(int64(binary.BigEndian.Uint64(body))), until: time.UnixMilli(int64(binary.BigEndian.Uint64(body[8:])))}
	if !valid(l.head, l.confirmed, l.until) {
		return nil, errTime
	}
	return l, nil
}

// Restore runs before listeners or refresh workers start. Never observe or
// republish a disk challenge and never borrow a later replica's expiry.
func (r *Reader) Restore(ctx context.Context) error {
	l, err := r.disk.load()
	if err != nil {
		return err
	}
	if r.now().Before(l.confirmed) {
		return errTime
	}
	err = pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := verifyShared(ctx, tx, l); err != nil {
			return err
		}
		l.confirmed = r.now()
		return r.check(ctx, tx, l, false)
	})
	if err != nil {
		return err
	}
	if !r.active.CompareAndSwap(nil, l) {
		return errFence
	}
	stats.Add("restored", 1)
	return nil
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Lock the access singleton after the transfer gate. A second statement
// uses a fresh READ COMMITTED snapshot and clock after all lock waits.
func (r *Reader) CheckTx(ctx context.Context, tx pgx.Tx, d Decision) error {
	l := r.active.Load()
	if l == nil || l.generation != d.Generation || !r.now().Add(access.Skew).Before(d.Until) {
		return errFence
	}
	if err := r.check(ctx, tx, l, true); err != nil {
		return err
	}
	if !r.now().Add(access.Skew).Before(d.Until) {
		return errTime
	}
	return nil
}
func (r *Reader) check(ctx context.Context, q querier, l *lease, lock bool) error {
	if r.disk.permit == "" {
		return errFence
	}
	if lock {
		var gen int64
		if err := q.QueryRow(ctx, "SELECT generation FROM logs_access WHERE singleton FOR SHARE").Scan(&gen); err != nil {
			return err
		}
	}
	var ok bool
	var dbTime time.Time
	h := l.head
	err := q.QueryRow(ctx, `SELECT generation>=$2 AND high>=generation AND content=$3 AND barrier=$3 AND origin=$4
 AND epoch=$5 AND policy=$6 AND revision=$1 AND observed_revision=$1
 AND (SELECT revision FROM logs_sync WHERE singleton)=$1
 AND EXISTS(SELECT FROM logs_current_permit WHERE activation=$7::uuid)
 AND digest IS NOT NULL AND image IS NOT NULL AND `+caughtUp+`,clock_timestamp() FROM logs_access WHERE singleton`,
		h.Revision, l.generation, h.ContentHash, h.Installation, h.Epoch, h.PolicyHash, r.disk.permit).Scan(&ok, &dbTime)
	if err != nil {
		return err
	}
	if !ok {
		return errFence
	}
	now := r.now()
	if now.Before(l.confirmed) || !aligned(now, l.confirmed.Round(0).Add(now.Sub(l.confirmed))) || !aligned(now, dbTime) || !valid(h, now, l.until) || !valid(h, dbTime, l.until) {
		return errTime
	}
	return nil
}

// Validate the currently published SQL image too. A peer can have renewed
// identical content while this process was offline. Its digest and issuance
// time then differ, but its decisions must match the private witness.
func verifyShared(ctx context.Context, tx pgx.Tx, l *lease) error {
	var image, digest []byte
	var generation, issued, expires int64
	if err := tx.QueryRow(ctx, `SELECT image,digest,generation,issued_ms,expires_ms FROM logs_access
 WHERE singleton AND octet_length(image)<=$1 AND octet_length(digest)=32`, access.MaxBytes).Scan(&image, &digest, &generation, &issued, &expires); err != nil {
		return err
	}
	frames, err := access.Decode(image)
	if err != nil {
		return err
	}
	f := frames[0]
	if f.Generation != generation || f.Generation < l.generation || !hmac.Equal(f.Header.ContentHash, l.head.ContentHash) ||
		f.Header.IssuedMs != issued || f.Header.ExpiresMs != expires || !hmac.Equal(frames[len(frames)-1].Seal.Digest, digest) {
		return errFence
	}
	if f.Generation == l.generation && !proto.Equal(f.Header, l.head) {
		return errFence
	}
	return verifyCatalogue(ctx, tx, l)
}

// A high-water cursor cannot prove that a restored catalogue contains every
// host and tombstone. Compare the rows and cursor under the same MVCC snapshot.
func verifyCatalogue(ctx context.Context, tx pgx.Tx, l *lease) error {
	var cursor int64
	if err := tx.QueryRow(ctx, "SELECT revision FROM logs_sync WHERE singleton").Scan(&cursor); err != nil {
		return err
	}
	if cursor < l.head.Revision {
		return errCatalogueBehind
	}
	if cursor != l.head.Revision {
		return errFence
	}
	rows, err := tx.Query(ctx, "SELECT hostid,revision,deleted FROM log_hosts")
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id, rev int64
		var deleted bool
		if err := rows.Scan(&id, &rev, &deleted); err != nil {
			return err
		}
		h := l.hosts[id]
		if h == nil || h.Revision != rev || h.Deleted != deleted {
			return errFence
		}
		seen++
	}
	if seen != len(l.hosts) {
		return errFence
	}
	return rows.Err()
}
