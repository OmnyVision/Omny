package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"net"
	"net/http"
	"omny.dev/pkg/protocol"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"omny.dev/pkg/health"
	logsv1 "omny.dev/proto/logs/v1"
	proxyv1 "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/alerter"
	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/api"
	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/bus"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/config"
	"omny.dev/server/internal/discovery"
	"omny.dev/server/internal/grpcapi"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/housekeeper"
	"omny.dev/server/internal/logging"
	"omny.dev/server/internal/metrics"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/poller"
	"omny.dev/server/internal/scheduler"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trapper"
	"omny.dev/server/internal/trends"
	"omny.dev/server/internal/trigger"
	"omny.dev/server/internal/worker"
	"omny.dev/server/internal/ws"
)

func main() {
	configPath := flag.String("config", "", "path to YAML config file")
	flag.Parse()

	if err := run(*configPath); err != nil {
		fatal("%v", err)
	}
}

// run выполняет инициализацию и запуск. Возвращает ошибку, чтобы уже
// инициализированные компоненты корректно закрылись через defer.
func run(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	cfg.ApplyDeploymentProfile()
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	log := logging.New(cfg.Logging)
	log.Info().Str("tls_accept", protocol.NormalizeMode(cfg.AgentTLS.Accept.Mode)).Str("tls_connect", protocol.NormalizeMode(cfg.AgentTLS.Connect.Mode)).Msg("configured TLS modes")

	// Роль сервера: api (REST/gRPC/WS) | worker (фоновые задачи) | all.
	isAPI := cfg.IsAPI()
	isWorker := cfg.IsWorker()

	// TLS-конфигурации (PSK/cert/mTLS) для всех соединений.
	agentConnectTLS, err := cfg.AgentTLS.Connect.ClientTLSConfig()
	if err != nil {
		return fmt.Errorf("agent connect tls: %w", err)
	}
	agentAcceptTLS, err := cfg.AgentTLS.Accept.ServerTLSConfig()
	if err != nil {
		return fmt.Errorf("agent accept tls: %w", err)
	}
	grpcTLS, err := cfg.TLS.ServerTLSConfig()
	if err != nil {
		return fmt.Errorf("grpc tls: %w", err)
	}
	gatewayTLS, err := cfg.TLS.ClientTLSConfig()
	if err != nil {
		return fmt.Errorf("gateway tls: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Хранилище (необязательно): без DSN сервер работает без персистентности.
	var st store.Store
	var pg *store.Postgres
	if cfg.DB.DSN != "" {
		pg, err = store.NewPostgres(ctx, cfg.DB.DSN)
		if err != nil {
			return fmt.Errorf("connect database: %w", err)
		}
		st = pg
		defer st.Close()
	} else {
		log.Warn().Msg("no DB DSN configured; running without storage")
	}

	c := cache.New()
	if st != nil {
		if err := c.Reload(ctx, st); err != nil {
			return fmt.Errorf("reload config cache: %w", err)
		}
	}

	m := metrics.New()
	if pg != nil {
		pg.SetMetrics(m)
		go collectPoolStats(ctx, pg, m)
		go collectDBStats(ctx, pg, m)
	}

	// Единый менеджер JWT для REST и WebSocket.
	var authManager *auth.Manager
	if cfg.JWTSecret != "" {
		authManager = auth.NewManager(cfg.JWTSecret, 24*time.Hour)
	}
	var tokenValidator ws.TokenValidator
	if authManager != nil {
		tokenValidator = func(token string) error {
			_, err := authManager.Verify(token)
			return err
		}
	}
	hub := ws.NewHub(log, tokenValidator)

	// Шина событий NATS (необязательна).
	var eventBus *bus.Bus
	if cfg.NATS.URL != "" {
		eventBus, err = bus.New(cfg.NATS.URL, cfg.NATS.Stream, log)
		if err != nil {
			log.Warn().Err(err).Msg("nats connect failed; continuing without event bus")
			eventBus = nil
		} else {
			defer eventBus.Close()
		}
	}

	// Запись истории (используется совместно poller/trapper/gRPC).
	var ingestion sync.WaitGroup
	var route *history.LogRoute
	var writer *history.Writer
	if st != nil {
		writer = history.NewWriter(st, log)
		writer.SetMetrics(m)
		pool, err := pgxpool.New(ctx, cfg.DB.DSN)
		if err != nil {
			return err
		}
		defer pool.Close()
		route = &history.LogRoute{Pool: pool}
		if addr := os.Getenv("LOGS_FORWARD_RPC"); addr != "" {
			transport := cfg.TLS
			if cfg.LogsTLS != nil {
				transport = *cfg.LogsTLS
			}
			forwardTLS, err := transport.ClientTLSConfig()
			if err != nil {
				return fmt.Errorf("logs forward tls: %w", err)
			}
			if forwardTLS == nil || transport.Mode != "cert" || forwardTLS.InsecureSkipVerify || forwardTLS.RootCAs == nil {
				return fmt.Errorf("LOGS_FORWARD_RPC requires verified mutual TLS")
			}

			forwardTLS.ServerName = "" // gRPC verifies the OmnyLogs authority.
			conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(forwardTLS)))
			if err != nil {
				return err
			}
			defer conn.Close()
			route.Client = logsv1.NewLogsServiceClient(conn)
		}
		writer.SetLogRoute(route)
	}

	// Конвейер обработки данных (только при наличии хранилища и роли worker/all).
	if st != nil && isWorker {
		engine := trigger.NewEngine(st, c, log)
		engine.SetBroadcast(func(channel string, payload any) {
			hub.Broadcast(channel, payload)
			if eventBus != nil {
				_ = eventBus.PublishBroadcast(channel, payload)
			}
		})
		alertEngine := alerting.New(st, log)
		engine.SetOnProblem(func(ctx context.Context, pr model.Problem) {
			if err := alertEngine.ProcessEvent(ctx, pr); err != nil {
				log.Error().Err(err).Msg("process alert event")
			}
		})
		engine.SetOnRecovery(func(ctx context.Context, triggerID uint64, name string, severity int) {
			if err := alertEngine.ProcessRecovery(ctx, triggerID, name, severity); err != nil {
				log.Error().Err(err).Msg("process recovery event")
			}
		})
		go alerter.New(st, log).Run(ctx)
		ingestion.Go(func() { pg.RunIngestJobs(ctx, engine.ProcessItem, log) })
		journalDir := cfg.PollJournal
		if journalDir == "" {
			journalDir = "/var/lib/omny-server/poll"
		}
		journal, err := history.OpenJournal(journalDir, writer)
		if err != nil {
			return fmt.Errorf("open poll journal: %w", err)
		}
		ingestion.Go(func() { journal.Run(ctx) })

		p := poller.NewPoller(3*time.Second, st, cfg.Gateway, st)
		p.SetMetrics(m)
		p.SetAgentTLSConfig(agentConnectTLS)
		p.SetGatewayTLSConfig(gatewayTLS)
		sched := scheduler.New(c, p, journal, log, 5*time.Second, cfg.Workers.Pollers)
		sched.SetMetrics(m)
		if cfg.WorkerCount > 1 {
			mgr := worker.NewManager(st, workerID(cfg.WorkerID), 30*time.Second)
			if !mgr.Acquire(ctx) {
				log.Warn().Msg("worker lease held by another worker; this worker will idle")
			}
			sched.SetManager(mgr)
		}
		ingestion.Go(func() { sched.Run(ctx) })

		go trends.NewAggregator(st, log).Run(ctx)

		hk := housekeeper.New(st, log)
		hk.SetMetrics(m)
		hk.SetLogRetention(cfg.Logs.RetentionDays)
		go hk.Run(ctx)

		disc := discovery.NewDiscoverer(st, log)
		go disc.Run(ctx)

		tr := trapper.New(c, writer, log)
		tr.SetStore(st)
		tr.SetSources(cfg.IngestSources)
		tr.SetTLSConfig(agentAcceptTLS)
		tr.SetAutoRegister(disc.AutoRegister)
		ingestion.Go(func() {
			if err := tr.Serve(ctx, cfg.TrapperListen); err != nil && ctx.Err() == nil {
				log.Error().Err(err).Msg("trapper stopped")
			}
		})

		// Синхронизация кэша через NATS: перезагружаем кэш при изменении конфигурации.
		if eventBus != nil {
			_ = eventBus.SubscribeBroadcast(ctx, "config.reload", func([]byte) {
				if err := c.Reload(ctx, st); err != nil {
					log.Error().Err(err).Msg("reload cache from nats")
				}
			})
		}
	}

	// Health/readiness: зависимости готовы, когда DB/NATS/gRPC доступны.
	healthReg := health.New()
	if st != nil {
		healthReg.Register(health.NewCheck("postgres", func(ctx context.Context) error {
			return st.Ping(ctx)
		}))
	}
	if eventBus != nil {
		healthReg.Register(health.NewCheck("nats", func(ctx context.Context) error {
			if eventBus.Healthy() {
				return nil
			}
			return errors.New("nats disconnected")
		}))
	}

	var httpServer *http.Server
	var grpcServer *grpc.Server

	// API-слой (REST + gRPC + WebSocket) — только в роли api/all.
	if isAPI {
		healthReg.Register(health.NewCheck("grpc", func(ctx context.Context) error {
			d := net.Dialer{Timeout: time.Second}
			conn, err := d.DialContext(ctx, "tcp", cfg.GRPCListen)
			if err != nil {
				return err
			}
			_ = conn.Close()
			return nil
		}))

		// HTTP-сервер (REST + WebSocket + метрики).
		apiServer := api.New(st, c, log)
		apiServer.SetLogRoute(route, os.Getenv("LOGS_FORWARD_HTTP"))
		apiServer.SetWriter(writer)
		if authManager != nil {
			apiServer.SetAuth(authManager)
		}
		apiServer.SetRateLimit(cfg.RateLimit.RequestsPerMinute, cfg.RateLimit.BodyLimitBytes)
		apiServer.SetOnConfigChange(func() {
			if eventBus != nil {
				_ = eventBus.PublishBroadcast("config.reload", map[string]any{"at": time.Now().Unix()})
			}
		})
		router := apiServer.Router()
		router.Get("/healthz", healthReg.HealthHandler())
		router.Get("/readyz", healthReg.ReadyHandler())
		router.Handle("/ws", hub)
		router.Handle("/metrics", m.Handler())

		// Cross-process fan-out: worker публикует realtime-события в NATS,
		// api-реплики пересылают их своим WebSocket-клиентам.
		if eventBus != nil {
			_ = eventBus.SubscribeBroadcast(ctx, "problems", func(data []byte) {
				hub.BroadcastRaw("problems", data)
			})
			_ = eventBus.SubscribeBroadcast(ctx, "events", func(data []byte) {
				hub.BroadcastRaw("events", data)
			})
		}

		httpServer = &http.Server{Addr: cfg.Listen, Handler: router}
		go func() {
			log.Info().Str("addr", cfg.Listen).Msg("http server started")
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Error().Err(err).Msg("http server failed")
			}
		}()

		grpcOpts := []grpc.ServerOption{grpc.MaxRecvMsgSize(history.MaxBytes)}
		if grpcTLS != nil {
			grpcOpts = append(grpcOpts, grpc.Creds(credentials.NewTLS(grpcTLS)))
		}
		grpcServer = grpc.NewServer(grpcOpts...)
		proxyReceiver := grpcapi.NewProxyServer(c, writer)
		if pg != nil {
			if cfg.LogsControlFingerprint != "" {
				control := grpcServer
				if cfg.LogsTLS != nil {
					transport, err := cfg.LogsTLS.ServerTLSConfig()
					if err != nil {
						return fmt.Errorf("logs control tls: %w", err)
					}
					listener, err := net.Listen("tcp", cfg.LogsControlListen)
					if err != nil {
						return fmt.Errorf("logs control listen: %w", err)
					}
					control = grpc.NewServer(grpc.Creds(credentials.NewTLS(transport)), grpc.MaxRecvMsgSize(history.MaxBytes))
					defer control.Stop()
					logsv1.RegisterLogsControlServer(control, &grpcapi.LogsControl{DB: pg, Config: &cfg})
					go func() {
						if err := control.Serve(listener); err != nil {
							log.Error().Err(err).Msg("logs control server failed")
							stop()
						}
					}()
				} else {
					logsv1.RegisterLogsControlServer(control, &grpcapi.LogsControl{DB: pg, Config: &cfg})
				}
			}
			proxyReceiver.SetBindings(cfg.ProxyBindings, pg)
		} else {
			proxyReceiver.SetBindings(cfg.ProxyBindings, nil)
		}
		proxyReceiver.SetSources(cfg.IngestSources)
		proxyv1.RegisterProxyServiceServer(grpcServer, proxyReceiver)
		grpcLis, err := net.Listen("tcp", cfg.GRPCListen)
		if err != nil {
			return fmt.Errorf("grpc listen: %w", err)
		}
		go func() {
			log.Info().Str("addr", cfg.GRPCListen).Msg("grpc server started")
			if err := grpcServer.Serve(grpcLis); err != nil {
				log.Error().Err(err).Msg("grpc server failed")
			}
		}()
	}

	<-ctx.Done()
	log.Info().Msg("shutting down")
	if writer != nil {
		writer.StopAdmission()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if httpServer != nil {
		_ = httpServer.Shutdown(shutdownCtx)
	}
	if grpcServer != nil {
		forceStop := context.AfterFunc(shutdownCtx, grpcServer.Stop)
		grpcServer.GracefulStop()
		forceStop()
	}
	if writer != nil {
		writer.Shutdown(shutdownCtx)
	}
	drained := make(chan struct{})
	go func() { ingestion.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-shutdownCtx.Done():
		log.Warn().Msg("ingest drain deadline reached")
	}
	log.Info().Msg("shutdown complete")
	return nil
}

// workerID формирует идентификатор worker'а для лизинга.
func workerID(id int) string {
	return fmt.Sprintf("worker-%d", id)
}

func fatal(format string, args ...any) {
	logger := logging.New(config.Default().Logging)
	logger.Fatal().Msgf(format, args...)
}

// collectPoolStats периодически публикует метрики пула соединений PostgreSQL.
func collectPoolStats(ctx context.Context, pg *store.Postgres, m *metrics.Registry) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s := pg.PoolStats()
			m.SetPoolStats(s.Acquired, s.Total, s.Idle, s.Max, s.WaitCount, s.WaitDuration)
		}
	}
}

// collectDBStats периодически публикует метрики гипертаблиц TimescaleDB.
func collectDBStats(ctx context.Context, pg *store.Postgres, m *metrics.Registry) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			stats, err := pg.DBStats(ctx)
			if err != nil {
				continue
			}
			for _, s := range stats {
				m.SetHypertableStats(s.Name, s.TotalBytes, s.Chunks, s.CompressedChunks)
			}
		}
	}
}
