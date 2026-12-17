package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"
	"omny.dev/logs/internal/api"
	"omny.dev/logs/internal/config"
	"omny.dev/logs/internal/ingest"
	"omny.dev/logs/internal/store"
)

func run() error {
	migrate := len(os.Args) == 2 && os.Args[1] == "migrate"
	if len(os.Args) > 1 && !migrate {
		return errors.New("usage: omny-logs [migrate]")
	}
	cfg, err := config.Load(!migrate)
	if err != nil {
		return err
	}
	poolConfig, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return errors.New("invalid LOGS_DSN")
	}
	poolConfig.MaxConns = cfg.MaxConns
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return err
	}
	defer db.Close()
	if migrate {
		return store.Migrate(ctx, db)
	}
	group, ctx := errgroup.WithContext(ctx)
	var lookup func(context.Context, uint64) (bool, error)
	if cfg.Control != "" {
		initCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		worker, closeWorker, err := ingest.Open(initCtx, cfg)
		cancel()
		if err != nil {
			return err
		}
		defer closeWorker()
		lookup = worker.Exists
		group.Go(func() error { return worker.Run(ctx, cfg) })
	}
	if lookup == nil {
		if err := store.Ready(ctx, db); err != nil {
			return err
		}
		var installed bool
		if err := db.QueryRow(ctx, "SELECT installed FROM logs_requires_authorization").Scan(&installed); err != nil {
			return err
		}
		if installed {
			return errors.New("installed permit requires an authenticated receiver")
		}
	}
	srv := http.Server{Addr: cfg.Listen, Handler: api.Handler(db, cfg.JWTSecret, cfg.Timeout, lookup), ReadHeaderTimeout: 5 * time.Second}
	group.Go(func() error {
		err := srv.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	group.Go(func() error {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	})
	return group.Wait()
}
func main() {
	if err := run(); err != nil {
		slog.Error("omny-logs", "error", err)
		os.Exit(1)
	}
}
