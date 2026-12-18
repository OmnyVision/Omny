package ingest

import (
	"context"
	"crypto/tls"
	"errors"
	"expvar"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials"
	"omny.dev/logs/internal/config"
	"omny.dev/logs/internal/snapshot"
	"omny.dev/logs/internal/store"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
)

func controlTarget(c config.Config) string {
	// Only opt in for a single DNS endpoint. Keep resolver URIs, IP literals
	// and the identity persisted by the snapshot reader unchanged.
	host, port, err := net.SplitHostPort(c.Control)
	if !c.ResolveControlOnDial || err != nil || host == "" || port == "" || net.ParseIP(host) != nil || strings.ContainsAny(c.Control, "/,[]?#%") {
		return c.Control
	}
	return "passthrough:///" + c.Control
}

func controlConnectParams() grpc.ConnectParams {
	retry := backoff.DefaultConfig
	retry.MaxDelay = 3 * time.Second
	return grpc.ConnectParams{Backoff: retry, MinConnectTimeout: 20 * time.Second}
}

// Open requires mutual TLS on all data and control connections.
func Open(ctx context.Context, c config.Config) (*Service, func(), error) {
	cert := &protocol.Cert{CAFile: c.CA, CertFile: c.Cert, KeyFile: c.Key}
	clientTLS, err := protocol.ClientTLSConfig(protocol.ModeCert, protocol.PSK{}, cert)
	if err != nil {
		return nil, nil, err
	}
	conn, err := grpc.NewClient(controlTarget(c),
		grpc.WithConnectParams(controlConnectParams()),
		grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	if err != nil {
		return nil, nil, err
	}
	dcfg, err := pgxpool.ParseConfig(c.WriterDSN)
	if err != nil {
		conn.Close()
		return nil, nil, errors.New("invalid LOGS_WRITER_DSN")
	}
	dcfg.MaxConns = c.MaxConns
	if c.WriterPassword != "" {
		dcfg.ConnConfig.Password = c.WriterPassword
	}
	db, err := pgxpool.NewWithConfig(ctx, dcfg)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	closeAll := func() { db.Close(); conn.Close() }
	s := &Service{db: db, local: snapshot.New(db), snapshots: pb.NewAccessSnapshotsClient(conn), control: pb.NewLogsControlClient(conn), adapter: c.Adapter, slots: make(chan struct{}, 16)}
	if err := store.Ready(ctx, db); err != nil {
		closeAll()
		return nil, nil, err
	}
	var installed bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM logs_permit)").Scan(&installed); err != nil {
		closeAll()
		return nil, nil, err
	}
	if c.StateDir != "" {
		if c.Adapter != "" {
			closeAll()
			return nil, nil, errors.New("autonomy requires direct inputs")
		}
		var p proof
		var permit string
		if installed {
			err := db.QueryRow(ctx, "SELECT activation::text,origin,epoch,transfer_epoch,replace(namespace::text,'-','') FROM logs_permit WHERE singleton").Scan(&permit, &p.Scope.Origin, &p.Scope.Authority, &p.Scope.Transfer, &p.Namespace.Generation)
			if err != nil {
				closeAll()
				return nil, nil, err
			}
			p.Namespace.Installation = strings.ReplaceAll(p.Scope.Origin, "-", "")
			s.ownership = &p
		} else {
			metrics.Add("activation_blocked", 1)
		}
		if err := s.local.Enable(c.StateDir, permit, c.Control, c.CA, c.Cert, c.Key); err != nil {
			closeAll()
			return nil, nil, err
		}
		control := backgroundControl{conn}
		metrics.Add("request_control_attempts", 0)
		s.control = pb.NewLogsControlClient(control)
		s.snapshots = pb.NewAccessSnapshotsClient(control)
		s.autonomous = true
		s.deferClaims = true
		if err := s.local.Restore(ctx); err != nil {
			metrics.Add("restore_unavailable", 1)
		}
		return s, closeAll, nil
	}
	if installed {
		closeAll()
		return nil, nil, errors.New("installed permit requires LOGS_STATE_DIR")
	}
	// The compatibility path still requires the remote catalogue.
	if err := s.Sync(ctx); err != nil {
		closeAll()
		return nil, nil, err
	}
	return s, closeAll, nil
}
func (s *Service) Run(ctx context.Context, c config.Config) error {
	tlsConfig, err := protocol.ServerTLSConfig(protocol.ModeCert, protocol.PSK{}, &protocol.Cert{CAFile: c.CA, CertFile: c.Cert, KeyFile: c.Key})
	if err != nil {
		return err
	}
	tcp, err := tls.Listen("tcp", c.TCP, tlsConfig)
	if err != nil {
		return err
	}
	defer tcp.Close()
	lis, err := net.Listen("tcp", c.GRPC)
	if err != nil {
		return err
	}
	defer lis.Close()
	rpc := grpc.NewServer(grpc.Creds(credentials.NewTLS(tlsConfig.Clone())), grpc.MaxRecvMsgSize(MaxBytes+128), grpc.MaxConcurrentStreams(16))
	pb.RegisterLogsServiceServer(rpc, s)
	group, ctx := errgroup.WithContext(ctx)
	metrics.Set("snapshot", expvar.Get("log_snapshot"))
	workers := context.WithValue(ctx, workerContext{}, true)
	group.Go(func() error { s.local.Run(workers, s.snapshots); return nil })
	group.Go(func() error { s.claimWorker(workers); return nil })
	group.Go(func() error { s.Workers(workers, c.RetentionDays); return nil })
	group.Go(func() error { return s.ServeTCP(ctx, tcp) })
	group.Go(func() error { return rpc.Serve(lis) })
	group.Go(func() error {
		<-ctx.Done()
		tcp.Close()
		done := make(chan struct{})
		go func() { rpc.GracefulStop(); close(done) }()
		select {
		case <-done:
		case <-time.After(Deadline):
			rpc.Stop()
			<-done
		}
		return nil
	})
	err = group.Wait()
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
