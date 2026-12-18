package ingest

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	pb "omny.dev/proto/logs/v1"
)

func (s *Service) Sync(ctx context.Context) error {
	for ctx.Err() == nil {
		var cursor int64
		if err := s.db.QueryRow(ctx, "SELECT revision FROM logs_sync").Scan(&cursor); err != nil {
			return err
		}
		page, err := s.control.Changes(ctx, &pb.Cursor{After: cursor})
		if err != nil {
			metrics.Add("control_errors", 1)
			return err
		}
		if cursor > page.HighWater {
			return errors.New("catalogue revision moved backwards")
		}
		if len(page.Events) == 0 {
			if cursor != page.HighWater {
				return errors.New("incomplete catalogue")
			}
			metrics.Set("catalog_lag", intValue(0))
			if s.autonomous {
				s.local.CatalogueChanged(cursor)
			}
			return nil
		}
		err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			var committed int64
			if err := tx.QueryRow(ctx, "SELECT revision FROM logs_sync FOR UPDATE").Scan(&committed); err != nil {
				return err
			}
			if cursor != committed {
				return nil
			}
			for _, h := range page.Events {
				if h.Revision != committed+1 || h.Revision > page.HighWater {
					return errors.New("non-contiguous catalogue")
				}
				if err := applyHost(ctx, tx, h); err != nil {
					return err
				}
				committed = h.Revision
			}
			_, err := tx.Exec(ctx, "UPDATE logs_sync SET revision=$1", committed)
			return err
		})
		if err != nil {
			return err
		}
		last := page.Events[len(page.Events)-1].Revision
		metrics.Set("catalog_lag", intValue(page.HighWater-last))
		if last == page.HighWater {
			if s.autonomous {
				s.local.CatalogueChanged(last)
			}
			return nil
		}
	}
	return ctx.Err()
}
func (s *Service) Cleanup(ctx context.Context, cutoff int64) error {
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var held bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(684551012)").Scan(&held); err != nil {
		// Discard a session whose lock result was lost.
		conn.Conn().Close(context.Background())
		return err
	}
	if !held {
		return nil
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := conn.Exec(unlock, "SELECT pg_advisory_unlock(684551012)"); err != nil {
			conn.Conn().Close(context.Background())
		}
	}()
	for ctx.Err() == nil {
		var enabled bool
		var removed int64
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, "SELECT logs_retention_allowed()").Scan(&enabled); err != nil || !enabled {
				return err
			}
			tag, err := tx.Exec(ctx, `DELETE FROM vm_logs WHERE logid IN
 (SELECT l.logid FROM vm_logs l JOIN log_hosts h USING(hostid)
 WHERE h.deleted OR l.clock<$1 ORDER BY l.clock,l.logid LIMIT 1000)`, cutoff)
			removed = tag.RowsAffected()
			return err
		})
		if err != nil {
			return err
		}
		if !enabled {
			return nil
		}
		if removed < 1000 {
			metrics.Set("retention_last_success", intValue(time.Now().Unix()))
			return nil
		}
	}
	return ctx.Err()
}
func (s *Service) Workers(ctx context.Context, days int) {
	syncTick := time.NewTicker(time.Second)
	defer syncTick.Stop()
	cleanupTick := time.NewTicker(time.Hour)
	defer cleanupTick.Stop()
	clean := func() {
		job, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		if err := s.Cleanup(job, time.Now().AddDate(0, 0, -days).Unix()); err != nil {
			slog.Error("log retention", "error", err)
			return
		}
	}
	// Cleanup has an independent budget and cannot stall catalogue replay.
	done := make(chan struct{})
	go func() {
		defer close(done)
		if s.autonomous {
			for !s.local.CatalogueVerified() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
		clean()
		for {
			select {
			case <-ctx.Done():
				return
			case <-cleanupTick.C:
				clean()
			}
		}
	}()
	defer func() { <-done }()
	var requested int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTick.C:
		case revision := <-s.local.SyncNeeded():
			// Bound extra polls to one per new revision even on a stalled catalogue.
			if revision <= requested {
				continue
			}
			requested = revision
		}
		job, cancel := context.WithTimeout(ctx, Deadline)
		err := s.Sync(job)
		cancel()
		if err != nil {
			slog.Error("log catalogue sync", "error", err)
		}
	}
}

// Each replica runs one bounded worker. The lease is committed before the RPC.
func (s *Service) claimWorker(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			job, cancel := context.WithTimeout(ctx, 8*time.Second)
			if err := s.resolveClaims(job); err != nil {
				metrics.Add("claim_errors", 1)
			}
			cancel()
		}
	}
}

func (s *Service) resolveClaims(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM log_claims WHERE sample_id IN
 (SELECT sample_id FROM log_claims c WHERE expires<=now() OR EXISTS (
 SELECT FROM log_claim_scope s WHERE (c.origin,c.epoch,c.transfer_epoch)<>(s.origin,s.epoch,s.transfer_epoch))
 ORDER BY expires LIMIT $1 FOR UPDATE SKIP LOCKED)`, MaxRows); err != nil {
		return err
	}
	var waiting int64
	if err := s.db.QueryRow(ctx, "SELECT count(*) FROM log_claims JOIN log_claim_scope USING(origin,epoch,transfer_epoch) WHERE conflict IS NULL AND expires>now()").Scan(&waiting); err != nil {
		return err
	}
	metrics.Set("claim_waiting", intValue(waiting))
	if waiting == 0 {
		return nil
	}
	var ids []string
	var lease string
	err := s.db.QueryRow(ctx, `WITH token AS (SELECT gen_random_uuid() AS id),
 picked AS (SELECT sample_id FROM log_claims JOIN log_claim_scope USING(origin,epoch,transfer_epoch)
 WHERE conflict IS NULL AND due<=now() AND expires>now() ORDER BY due LIMIT $1 FOR UPDATE OF log_claims SKIP LOCKED),
 claimed AS (UPDATE log_claims c SET lease=token.id,due=now()+interval '15 seconds',attempts=attempts+1
 FROM picked,token WHERE c.sample_id=picked.sample_id RETURNING c.sample_id)
 SELECT id::text,ARRAY(SELECT sample_id FROM claimed) FROM token`, MaxRows).Scan(&lease, &ids)
	if err != nil || len(ids) == 0 {
		return err
	}
	result, rpcErr := s.claim(ctx, ids)
	var conflicts []string
	for id, owner := range result {
		if owner == metricOwner {
			conflicts = append(conflicts, id)
		}
	}
	tag, err := s.db.Exec(ctx, `UPDATE log_claims c SET lease=NULL,
 conflict=CASE WHEN $2 THEN sample_id=ANY($3::text[]) ELSE NULL END,
 due=now()+interval '1 second'*(0.5+random())*power(2,least(attempts,8))
 FROM log_claim_scope s WHERE lease=$1 AND (c.origin,c.epoch,c.transfer_epoch)=(s.origin,s.epoch,s.transfer_epoch)`, lease, rpcErr == nil, append([]string{}, conflicts...))
	if err != nil {
		return err
	}
	if rpcErr != nil {
		metrics.Add("claim_retry", tag.RowsAffected())
		return rpcErr
	}
	if tag.RowsAffected() == int64(len(ids)) {
		metrics.Add("claim_conflict", int64(len(conflicts)))
		metrics.Add("claim_resolved", int64(len(ids)-len(conflicts)))
	}
	return nil
}
