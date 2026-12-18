package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

var (
	errTime            = errors.New("snapshot clock or lease invalid")
	errFence           = errors.New("snapshot fenced")
	errCatalogueBehind = fmt.Errorf("%w: local catalogue behind snapshot", errFence)
)

type lease struct {
	*index
	head             *pb.AccessHeader
	generation       int64
	confirmed, until time.Time
}

type Reader struct {
	disk       *witness
	db         *pgxpool.Pool
	now        func() time.Time
	active     atomic.Pointer[lease]
	wake       chan struct{}
	syncNeeded chan int64
}

func New(db *pgxpool.Pool) *Reader {
	return &Reader{db: db, now: time.Now, wake: make(chan struct{}, 1), syncNeeded: make(chan int64, 1)}
}

// CatalogueVerified allows retention to use tombstones only after a complete
// local catalogue has been matched against a verified snapshot.
func (r *Reader) CatalogueVerified() bool { return r.active.Load() != nil }

func valid(h *pb.AccessHeader, now, until time.Time) bool {
	issued := time.UnixMilli(h.IssuedMs)
	expires := time.UnixMilli(h.ExpiresMs)
	return h.IssuedMs > 0 && h.ExpiresMs > h.IssuedMs && h.ExpiresMs-h.IssuedMs <= access.TTL.Milliseconds() &&
		!issued.After(now.Add(access.Skew)) && !until.After(expires) && now.Add(access.Skew).Before(until)
}

// Only a verified, challenge-bound header can advance the shared fence.
// An interrupted renewal with identical content leaves the old lease usable.
func (r *Reader) observe(ctx context.Context, f *pb.AccessFrame, until time.Time, transfer int64) error {
	h := f.Header
	if !valid(h, r.now(), until) {
		return errTime
	}
	// Even if the gate or a lost commit response prevents a durable fence,
	// this process has observed a potential revocation.
	if old := r.active.Load(); old != nil && old.head.Installation == h.Installation && f.Generation > old.generation && !bytes.Equal(h.ContentHash, old.head.ContentHash) {
		r.active.CompareAndSwap(old, nil)
		if r.disk != nil {
			if err := r.disk.invalidate(); err != nil {
				return err
			}
		}
	}
	return pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL synchronous_commit=on"); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE logs_access SET origin=$1,high=$2,epoch=$3,policy=$4,barrier=$5,observed_revision=$6,
 observed_transfer=$7, invalid_through=CASE
    WHEN barrier IS DISTINCT FROM $5 OR observed_transfer IS DISTINCT FROM $7 THEN high
    ELSE invalid_through END
 FROM logs_access_source
 WHERE transfer_epoch=$7 AND NOT paused AND (expected_origin IS NULL OR expected_origin=$1)
 AND singleton AND (origin IS NULL OR origin=$1) AND high<$2
 AND (epoch<$3 OR (epoch=$3 AND policy=$4)) AND observed_revision<=$6`,
			h.Installation, f.Generation, h.Epoch, h.PolicyHash, h.ContentHash, h.Revision, transfer)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errFence
		}
		return nil
	})
}

// Both the seal and each read require the exact transfer observed at the header.
// Repeatable read aborts a writer if the gate changed while its trigger waited.
const caughtUp = `EXISTS (SELECT FROM logs_access_source
 WHERE NOT paused AND transfer_epoch=observed_transfer
 AND (expected_origin IS NULL OR expected_origin=origin))
 AND invalid_through<$2 AND (SELECT revision FROM logs_sync WHERE singleton) <= $1
 AND NOT EXISTS(SELECT FROM log_hosts WHERE revision>$1)`

func (r *Reader) publish(ctx context.Context, frames []*pb.AccessFrame, until time.Time) error {
	x, err := makeIndex(frames)
	if err != nil {
		return err
	}
	data, err := access.Encode(frames)
	if err != nil {
		return err
	}
	f := frames[0]
	h := f.Header
	l := &lease{index: x, head: h, generation: f.Generation, until: until}
	err = pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL synchronous_commit=on"); err != nil {
			return err
		}
		// A failed Restore leaves no active lease. A new generation alone
		// cannot repair a missing row at an already consumed revision.
		if old := r.active.Load(); r.disk != nil && (old == nil || !bytes.Equal(old.head.ContentHash, h.ContentHash)) {
			if err := verifyCatalogue(ctx, tx, l); err != nil {
				return err
			}
		}
		// UPDATE takes the transfer gate before locking the singleton. Recheck
		// clock_timestamp after lock waits and roll back if the lease ran out.
		var dbTime time.Time
		err := tx.QueryRow(ctx, `UPDATE logs_access SET revision=$1,generation=$2,content=$3,digest=$4,
 issued_ms=$5,expires_ms=$6,image=$7 WHERE singleton AND high=$2 AND generation<$2 AND barrier=$3
 AND origin=$8 AND epoch=$9 AND policy=$10 AND observed_revision=$1 AND `+caughtUp+` RETURNING clock_timestamp()`,
			h.Revision, f.Generation, h.ContentHash, frames[len(frames)-1].Seal.Digest, h.IssuedMs, h.ExpiresMs, data, h.Installation, h.Epoch, h.PolicyHash).Scan(&dbTime)
		if errors.Is(err, pgx.ErrNoRows) {
			return errFence
		}
		if err != nil {
			return err
		}
		l.confirmed = r.now()
		if !valid(h, l.confirmed, until) || !valid(h, dbTime, until) || !aligned(l.confirmed, dbTime) {
			return errTime
		}
		return nil
	})
	if err == nil {
		if r.disk != nil {
			if err := r.disk.save(l, data); err != nil {
				return err
			}
		}
		for {
			old := r.active.Load()
			if old != nil && old.generation >= f.Generation {
				return errFence
			}
			if r.active.CompareAndSwap(old, l) {
				break
			}
		}
	}
	return err
}

func aligned(a, b time.Time) bool { return a.Sub(b).Abs() <= access.Skew }

// One MVCC statement checks the process witness against both shared heads
// and any catalogue evidence received independently through applyHost.
func (r *Reader) current(ctx context.Context) (*index, Decision) {
	d := Decision{Category: Unknown, Reason: "unconfirmed"}
	l := r.active.Load()
	if l == nil {
		return nil, d
	}
	d.Generation = l.generation
	d.Until = l.until
	if r.disk != nil {
		if err := r.check(ctx, r.db, l, false); err != nil {
			d.Reason = reason(err)
			if errors.Is(err, errTime) {
				stats.Add("expired_or_clock", 1)
				r.active.CompareAndSwap(l, nil)
			}
			return nil, d
		}
		return l.index, d
	}
	var ok bool
	var dbTime time.Time
	err := r.db.QueryRow(ctx, `SELECT generation>=$2 AND content=$3 AND barrier=$3 AND origin=$4 AND `+caughtUp+`,clock_timestamp() FROM logs_access WHERE singleton`,
		l.head.Revision, l.generation, l.head.ContentHash, l.head.Installation).Scan(&ok, &dbTime)
	if err != nil {
		d.Reason = "database"
		return nil, d
	}
	now := r.now()
	// Compare wall time with monotonic elapsed time even after a suspend or NTP step.
	expected := l.confirmed.Round(0).Add(now.Sub(l.confirmed))
	switch {
	case !ok:
		d.Reason = "superseded"
	case now.Before(l.confirmed) || !aligned(now, expected) || !aligned(now, dbTime):
		d.Reason = "clock"
	case !valid(l.head, now, l.until) || !valid(l.head, dbTime, l.until):
		d.Reason = "expired"
	default:
		return l.index, d
	}
	r.active.CompareAndSwap(l, nil)
	return nil, d
}
