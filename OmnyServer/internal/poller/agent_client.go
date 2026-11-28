package poller

import (
	"context"
	"crypto/tls"
	"net"
	"time"

	"omny.dev/pkg/protocol"
)

// AgentClient — клиент пассивных проверок для агентов Zabbix/Omny (порт 10050).
type AgentClient struct {
	format    protocol.Format
	addr      string
	timeout   time.Duration
	tlsConfig *tls.Config
}

// NewAgentClient создаёт клиент для указанного host:port.
func NewAgentClient(addr string, timeout time.Duration) *AgentClient {
	return &AgentClient{format: protocol.Line, addr: addr, timeout: timeout}
}

// SetFormat selects the wire format for subsequent requests.
func (c *AgentClient) SetFormat(name string) error {
	format, err := protocol.ParseFormat(name)
	if err != nil {
		return err
	}
	c.format = format
	return nil
}

// SetTLSConfig подключает TLS (PSK/cert) для пассивных проверок.
func (c *AgentClient) SetTLSConfig(cfg *tls.Config) { c.tlsConfig = cfg }

// Get запрашивает у агента значение по ключу по JSON-протоколу,
// а для агентов младше 3.4 — по текстовому протоколу.
func (c *AgentClient) Get(ctx context.Context, key string) (string, error) {
	d := net.Dialer{Timeout: c.timeout}
	conn, err := d.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	raw := conn
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	if err := conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return "", err
	}

	// TLS-обёртка (PSK/cert) для пассивных проверок.
	if c.tlsConfig != nil {
		tlsConn := tls.Client(conn, c.tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return "", err
		}
		conn = tlsConn
	}

	return c.format.Poll(conn, key, c.timeout, 1<<20)
}
