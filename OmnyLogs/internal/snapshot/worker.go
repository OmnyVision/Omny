package snapshot

import (
	"context"
	"crypto/rand"
	"errors"
	"expvar"
	jitter "math/rand/v2"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

func (r *Reader) Refresh(parent context.Context, c pb.AccessSnapshotsClient) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	// Capture the boundary before issuing the challenge, even if the first
	// header itself is delayed across a pause. Transport-only probes have no DB.
	var transfer int64
	if r.db != nil {
		if err := r.db.QueryRow(ctx, "SELECT transfer_epoch FROM logs_access_source").Scan(&transfer); err != nil {
			return err
		}
	}
	req := &pb.AccessRequest{Challenge: make([]byte, 32)}
	rand.Read(req.Challenge)
	ctx = metadata.AppendToOutgoingContext(ctx, access.CompactMetadata, "1")
	stream, err := c.Fetch(ctx, req, grpc.MaxCallRecvMsgSize(access.PageBytes))
	if err != nil {
		return err
	}
	var until time.Time
	frames, err := access.Receive(stream.Recv, req.Challenge, func(f *pb.AccessFrame) error {
		p, ok := peer.FromContext(stream.Context())
		if !ok {
			return access.ErrInvalid
		}
		limit, err := access.PeerLimit(p, r.now())
		if err != nil {
			return err
		}
		until = time.UnixMilli(f.Header.ExpiresMs)
		if limit.Before(until) {
			until = limit
		}
		if r.db == nil {
			return errFence
		}
		return r.observe(ctx, f, until, transfer)
	})
	if err != nil {
		return err
	}
	err = r.publish(ctx, frames, until)
	if errors.Is(err, errCatalogueBehind) {
		// Publication failed closed. Let the existing Changes worker catch up
		// without waiting for the next poll or blocking Fetch.
		select {
		case r.syncNeeded <- frames[0].Header.Revision:
		default:
		}
	}
	return err
}

var stats = expvar.NewMap("log_snapshot")

func reason(err error) string {
	switch {
	case errors.Is(err, errTime):
		return "time"
	case errors.Is(err, errFence):
		return "fenced"
	case errors.Is(err, access.ErrInvalid):
		return "invalid"
	case errors.Is(err, access.ErrLimit), status.Code(err) == codes.ResourceExhausted:
		return "capacity"
	case status.Code(err) == codes.Unimplemented:
		return "unsupported"
	case status.Code(err) == codes.Unauthenticated:
		return "authentication"
	default:
		return "unavailable"
	}
}

func (r *Reader) SyncNeeded() <-chan int64 { return r.syncNeeded }

// Notify on every successful sync, including when a peer advanced the cursor.
func (r *Reader) CatalogueChanged(cursor int64) {
	if r.disk == nil {
		return
	}
	if l := r.active.Load(); l != nil && l.head.Revision == cursor {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// A peer may commit Sync between two one-second Changes polls. Read only the
// local singleton here. Client requests never trigger control traffic.
func (r *Reader) waitRefresh(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var tick <-chan time.Time
	if r.disk != nil && r.active.Load() != nil {
		poll := time.NewTicker(200 * time.Millisecond)
		defer poll.Stop()
		tick = poll.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-tick:
			job, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
			var cursor int64
			err := r.db.QueryRow(job, "SELECT revision FROM logs_sync WHERE singleton").Scan(&cursor)
			cancel()
			if err == nil {
				r.CatalogueChanged(cursor)
			}
		case <-r.wake:
			stats.Add("catalogue_refresh", 1)
			select {
			case <-ctx.Done():
			case <-time.After(jitter.N(40 * time.Millisecond)):
			}
			return
		}
	}
}

func (r *Reader) Run(ctx context.Context, c pb.AccessSnapshotsClient) {
	// expvar holds the map read lock while invoking lease. current may
	// count the first expiry here, so register its key before the callback.
	stats.Add("expired_or_clock", 0)
	stats.Set("lease", expvar.Func(func() any {
		job, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		l := r.active.Load()
		if l == nil {
			return map[string]any{"trusted": false, "reason": "unconfirmed"}
		}
		x, d := r.current(job)
		now := r.now()
		return map[string]any{
			"trusted":      x != nil && d.Generation == l.generation,
			"age_ms":       now.UnixMilli() - l.head.IssuedMs,
			"remaining_ms": max(0, l.until.Sub(now).Milliseconds()-access.Skew.Milliseconds()),
			"cursor":       l.head.Revision,
			"generation":   l.generation,
			"reason":       d.Reason,
		}
	}))
	// Keep replicas started together from colliding on every repeatable-read cut.
	for ctx.Err() == nil {
		started := time.Now()
		err := r.Refresh(ctx, c)
		if err != nil {
			stats.Add("failures", 1)
			stats.Add(reason(err), 1)
		} else {
			v := new(expvar.Int)
			v.Set(r.now().Unix())
			stats.Set("last_success", v)
		}
		interval := 15*time.Second - jitter.N(time.Second)
		if err != nil && r.disk != nil {
			interval = time.Second + jitter.N(500*time.Millisecond)
			if errors.Is(err, errFence) && r.active.Load() != nil {
				interval = 150*time.Millisecond + jitter.N(100*time.Millisecond)
			}
		}
		r.waitRefresh(ctx, max(100*time.Millisecond, interval-time.Since(started)))
	}
}
