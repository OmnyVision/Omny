package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	gatewayv1 "omny.dev/proto/gateway/v1"

	"omny.dev/pkg/health"

	"omny.dev/gateway/internal/config"
	"omny.dev/gateway/internal/grpcapi"
	"omny.dev/gateway/internal/jmx"
	"omny.dev/gateway/internal/snmp"
	"omny.dev/gateway/internal/snmptrap"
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Настройка gRPC-сервиса GatewayService (JMX + SNMP) с mTLS.
	tlsCfg, err := cfg.TLS.ServerTLSConfig()
	if err != nil {
		log.Fatal().Err(err).Msg("tls config")
	}
	var grpcOpts []grpc.ServerOption
	if tlsCfg != nil {
		grpcOpts = append(grpcOpts, grpc.Creds(credentials.NewTLS(tlsCfg)))
	}
	grpcServer := grpc.NewServer(grpcOpts...)
	jolokia, err := jmx.NewJolokia(cfg.Jolokia)
	if err != nil {
		log.Fatal().Err(err).Msg("jolokia config")
	}
	forward, err := snmptrap.Open(cfg.Traps, log)
	if err != nil {
		log.Fatal().Err(err).Msg("trap forwarding config")
	}
	defer forward.Close()
	gatewayv1.RegisterGatewayServiceServer(grpcServer, grpcapi.New(jolokia, snmp.New()))
	lis, err := net.Listen("tcp", cfg.GRPCListen)
	if err != nil {
		log.Fatal().Err(err).Msg("grpc listen")
	}
	go func() {
		log.Info().Str("addr", cfg.GRPCListen).Msg("grpc server started")
		if err := grpcServer.Serve(lis); err != nil {
			log.Error().Err(err).Msg("grpc server failed")
		}
	}()

	// Приёмник SNMP-трапов (жизненный цикл связан с ctx).
	senderCtx, cancelSender := context.WithCancel(context.Background())
	senderDone := make(chan struct{})
	go func() { defer close(senderDone); forward.Run(senderCtx) }()
	receiverDone := make(chan struct{})
	receiver := snmptrap.New(cfg.SNMPTrapListen, log, forward.Handle)
	go func() {
		defer close(receiverDone)
		if err := receiver.Run(ctx); err != nil && ctx.Err() == nil {
			log.Error().Err(err).Msg("snmp trap receiver stopped")
		}
	}()

	// Health/readiness: gRPC listener + SNMP trap receiver.
	healthReg := health.New()
	healthReg.Register(health.NewCheck("grpc", func(ctx context.Context) error {
		d := net.Dialer{Timeout: time.Second}
		conn, err := d.DialContext(ctx, "tcp", cfg.GRPCListen)
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}))
	healthReg.Register(health.NewCheck("snmptrap", func(ctx context.Context) error {
		if receiver.Running() {
			return nil
		}
		return errors.New("snmp trap receiver not running")
	}))
	go func() {
		log.Info().Str("addr", cfg.HealthListen).Msg("health server started")
		mux := http.NewServeMux()
		mux.Handle("/", healthReg.Handler())
		mux.HandleFunc("/metrics", forward.Metrics)
		if err := http.ListenAndServe(cfg.HealthListen, mux); err != nil && ctx.Err() == nil {
			log.Error().Err(err).Msg("health server failed")
		}
	}()

	<-ctx.Done()
	log.Info().Msg("shutting down")
	<-receiverDone
	cancelSender()
	<-senderDone
	grpcServer.GracefulStop()
	log.Info().Msg("shutdown complete")
}
