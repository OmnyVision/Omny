package sender

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	proxyv1 "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/model"
)

// Sender — gRPC-клиент сервиса ProxyService.
type Sender struct {
	mu        sync.Mutex
	addr      string
	timeout   time.Duration
	tlsConfig *tls.Config
	conn      *grpc.ClientConn
	client    proxyv1.ProxyServiceClient
}

func New(addr string, timeout time.Duration) *Sender {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &Sender{addr: addr, timeout: timeout}
}

// SetTLSConfig подключает mTLS для соединения с omny-server.
func (s *Sender) SetTLSConfig(cfg *tls.Config) { s.tlsConfig = cfg }

// GetConfig запрашивает конфигурацию прокси у сервера.
func (s *Sender) GetConfig(ctx context.Context, req *proxyv1.ProxyConfigRequest) (*proxyv1.ProxyConfig, error) {
	if err := s.connect(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var header metadata.MD
	cfg, err := s.client.GetConfig(ctx, req, grpc.Header(&header))
	if err != nil {
		return nil, err
	}
	if !assigned(header) {
		return nil, errors.New("server does not support assigned snapshots")
	}
	return cfg, nil
}

// SendEntries потоково отправляет записи на сервер и возвращает подтверждение.
func (s *Sender) SendEntries(ctx context.Context, batch string, entries []model.Entry) (*proxyv1.SendDataResponse, error) {
	if err := s.connect(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	stream, err := s.client.SendData(ctx)
	if err != nil {
		return nil, err
	}
	header, err := stream.Header()
	if err != nil {
		return nil, err
	}
	if !assigned(header) {
		return nil, errors.New("server does not support historical assignments")
	}
	for _, e := range entries {
		pd := e.Fragment(batch)
		if err := stream.Send(pd); err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}
	return stream.CloseAndRecv()
}

func (s *Sender) Close() {
	if s.conn != nil {
		_ = s.conn.Close()
	}
}

func (s *Sender) connect() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return nil
	}
	var creds credentials.TransportCredentials = insecure.NewCredentials()
	if s.tlsConfig != nil {
		creds = credentials.NewTLS(s.tlsConfig)
	}
	conn, err := grpc.NewClient(s.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		return err
	}
	s.conn = conn
	s.client = proxyv1.NewProxyServiceClient(conn)
	return nil
}

func assigned(header metadata.MD) bool {
	v := header.Get("omny-proxy-assignment")
	return len(v) == 1 && v[0] == "1"
}
