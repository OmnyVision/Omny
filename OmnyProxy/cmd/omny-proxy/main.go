package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"omny.dev/pkg/protocol"
	"os"
	"os/signal"
	"syscall"

	"github.com/rs/zerolog"

	"omny.dev/pkg/health"
	"omny.dev/proxy/internal/config"
	"omny.dev/proxy/internal/proxy"
)

func main() {
	configPath := flag.String("config", "", "path to YAML config file")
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
	log.Info().Str("grpc_tls_connect", protocol.NormalizeMode(cfg.TLS.Mode)).Str("tls_accept", protocol.NormalizeMode(cfg.AgentTLS.Accept.Mode)).Str("tls_connect", protocol.NormalizeMode(cfg.AgentTLS.Connect.Mode)).Msg("configured TLS modes")

	p, err := proxy.New(cfg, log)
	if err != nil {
		log.Fatal().Err(err).Msg("init proxy")
	}
	defer p.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Health/readiness + observability-метрики (/status).
	healthReg := health.New()
	healthReg.Register(health.NewCheck("spool", func(ctx context.Context) error {
		return p.SpoolWritable()
	}))
	mux := http.NewServeMux()
	mux.Handle("/", healthReg.Handler())
	mux.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.Status())
	})
	go func() {
		log.Info().Str("addr", cfg.HealthListen).Msg("health server started")
		if err := http.ListenAndServe(cfg.HealthListen, mux); err != nil && ctx.Err() == nil {
			log.Error().Err(err).Msg("health server failed")
		}
	}()

	log.Info().Str("server", cfg.Server).Str("trapper", cfg.TrapperListen).Msg("proxy started")
	if err := p.Run(ctx); err != nil {
		log.Error().Err(err).Msg("proxy stopped")
	}
	log.Info().Msg("shutdown complete")
}
