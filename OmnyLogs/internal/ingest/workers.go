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
		if err := s.DB.QueryRow(ctx, "SELECT revision FROM logs_sync").Scan(&cursor); err != nil {
			return err
		}
		page, err := s.Control.Changes(ctx, &pb.Cursor{After: cursor})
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
			return nil
		}
		err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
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
			return nil
		}
	}
	return ctx.Err()
}
func (s *Service) Cleanup(ctx context.Context, cutoff int64) error {
	conn, err := s.DB.Acquire(ctx)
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTick.C:
			job, cancel := context.WithTimeout(ctx, Deadline)
			err := s.Sync(job)
			cancel()
			if err != nil {
				slog.Error("log catalogue sync", "error", err)
			}
		}
	}
}
