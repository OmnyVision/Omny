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
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/pkg/health"
	"omny.dev/pkg/protocol"

	"omny.dev/agent/internal/agent"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
)

func main() {
	configPath := flag.String("config", "", "path to config file")
	adopt := flag.Bool("adopt-legacy-queue", false, "bind the existing unowned SQLite queue to the configured server and host")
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
		plugin.NewSystemPlugin(ctx),
		plugin.NewMemoryPlugin(),
		plugin.NewVFSPlugin(),
		plugin.NewProcPlugin(),
		plugin.NewDiscoveryPlugin(),
	)

	listener := agent.NewListener(reg, cfg, log)
	listenAddr := fmt.Sprintf(":%d", cfg.ListenPort)
	passive, err := listener.Listen(listenAddr)
	if err != nil {
		log.Fatal().Err(err).Msg("open passive listener")
	}
	defer passive.Close()
	healthSocket, err := net.Listen("tcp", cfg.HealthListen)
	if err != nil {
		log.Fatal().Err(err).Msg("open health listener")
	}
	defer healthSocket.Close()
	healthReg := health.New()
	healthReg.Register(health.NewCheck("listener", func(context.Context) error { return ctx.Err() }))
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
		if err := store.Bind(ctx, cfg.ServerActive, cfg.Hostname, *adopt); err != nil {
			log.Fatal().Err(err).Msg("bind queue")
		}
		sched, err := agent.NewScheduler(reg, cfg, log, store)
		if err != nil {
			log.Fatal().Err(err).Msg("initialize scheduler")
		}
		mux.HandleFunc("/status", statusHandler(store, sched))
		workers.Go(func() { sched.Run(ctx) })
		if cfg.Logs.Enabled {
			lc := agent.NewLogCollector(cfg, log, store)
			workers.Go(func() { lc.Run(ctx) })
		}
	}
	healthServer := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	failures := make(chan error, 2)
	workers.Go(func() {
		if err := listener.Serve(ctx, passive); err != nil {
			failures <- err
			stop()
		}
	})
	workers.Go(func() {
		if err := healthServer.Serve(healthSocket); err != nil && err != http.ErrServerClosed {
			failures <- err
			stop()
		}
	})
	log.Info().Str("passive", passive.Addr().String()).Str("health", healthSocket.Addr().String()).Msg("agent listeners started")
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := healthServer.Shutdown(shutdown); err != nil {
		healthServer.Close()
	}
	workers.Wait()
	select {
	case err := <-failures:
		log.Fatal().Err(err).Msg("listener stopped")
	default:
	}
	log.Info().Msg("shutting down")
}

func statusHandler(store *outbox.Store, sched *agent.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
	}
}
