//go:build cgo

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"omny.dev/pkg/protocol"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"omny.dev/agent/internal/outbox"

	"github.com/rs/zerolog"

	"omny.dev/agent/internal/agent"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/health"
)

func main() {
	configPath := flag.String("config", "", "path to config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "invalid config: %v\n", err)
		os.Exit(1)
	}

	log := zerolog.New(zerolog.ConsoleWriter{Out: os.Stderr}).With().Timestamp().Logger()
	log.Info().Str("tls_accept", protocol.NormalizeMode(cfg.TLSAccept)).Str("tls_connect", protocol.NormalizeMode(cfg.TLSConnect)).Msg("configured TLS modes")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	reg := plugin.NewRegistry(
		plugin.NewAgentPlugin(),
		plugin.NewSystemPlugin(),
		plugin.NewMemoryPlugin(),
		plugin.NewVFSPlugin(),
		plugin.NewProcPlugin(),
		plugin.NewDiscoveryPlugin(),
	)

	listener := agent.NewListener(reg, cfg, log)
	listenAddr := fmt.Sprintf(":%d", cfg.ListenPort)
	go func() {
		log.Info().Str("addr", listenAddr).Msg("passive listener started")
		if err := listener.Serve(ctx, listenAddr); err != nil && ctx.Err() == nil {
			log.Error().Err(err).Msg("listener stopped")
		}
	}()

	// Health/readiness: пассивный listener готов, когда порт принимает соединения.
	healthReg := health.New()
	healthReg.Register(health.NewCheck("listener", func(ctx context.Context) error {
		d := net.Dialer{Timeout: time.Second}
		conn, err := d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", cfg.ListenPort))
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}))
	mux := http.NewServeMux()
	mux.Handle("/", healthReg.Handler())
	var workers sync.WaitGroup
	if cfg.ServerActive != "" {
		if err := os.MkdirAll(cfg.QueueDir, 0700); err != nil {
			log.Fatal().Err(err).Msg("create queue directory")
		}
		db, err := sql.Open("sqlite3", filepath.Join(cfg.QueueDir, "agent.db"))
		if err != nil {
			log.Fatal().Err(err).Msg("open queue")
		}
		defer db.Close()
		store, err := outbox.Open(ctx, db, cfg.QueueBytes)
		if err != nil {
			log.Fatal().Err(err).Msg("initialize queue")
		}
		defer store.Close()
		sched := agent.NewScheduler(reg, cfg, log, store)
		mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
			st, err := store.Status(r.Context())
			if err != nil {
				http.Error(w, "queue unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(struct {
				outbox.Status
				Delivery string `json:"delivery"`
			}{st, sched.DeliveryState()})
		})
		workers.Go(func() { sched.Run(ctx) })
		if cfg.Logs.Enabled {
			lc := agent.NewLogCollector(cfg, log, store)
			workers.Go(func() { lc.Run(ctx) })
		}
	}
	go func() {
		log.Info().Str("addr", cfg.HealthListen).Msg("health server started")
		if err := http.ListenAndServe(cfg.HealthListen, mux); err != nil && ctx.Err() == nil {
			log.Error().Err(err).Msg("health server failed")
		}
	}()

	<-ctx.Done()
	workers.Wait()
	log.Info().Msg("shutting down")
}
