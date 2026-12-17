package ingest

import (
	"context"
	"crypto/tls"
	"errors"
	"expvar"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"omny.dev/logs/internal/config"
	"omny.dev/logs/internal/snapshot"
	"omny.dev/logs/internal/store"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
)

// Open requires mutual TLS on all data and control connections.
func Open(ctx context.Context, c config.Config) (*Service, func(), error) {
	cert := &protocol.Cert{CAFile: c.CA, CertFile: c.Cert, KeyFile: c.Key}
	clientTLS, err := protocol.ClientTLSConfig(protocol.ModeCert, protocol.PSK{}, cert)
	if err != nil {
		return nil, nil, err
	}
	conn, err := grpc.NewClient(c.Control, grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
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
	s := &Service{DB: db, Local: snapshot.New(db), snapshots: pb.NewAccessSnapshotsClient(conn), Control: pb.NewLogsControlClient(conn), Adapter: c.Adapter, Slots: make(chan struct{}, 16)}
	if err := store.Ready(ctx, db); err != nil {
		closeAll()
		return nil, nil, err
	}
	// Refuse to serve an incomplete restored catalogue.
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
	group.Go(func() error { s.Local.Run(ctx, s.snapshots); return nil })
	group.Go(func() error { s.claimWorker(ctx); return nil })
	group.Go(func() error { s.Workers(ctx, c.RetentionDays); return nil })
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
