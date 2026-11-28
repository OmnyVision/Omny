package poller

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"time"

	"omny.dev/pkg/protocol"
	proxyv1 "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/model"
	"omny.dev/proxy/internal/spool"
)

// Poller опрашивает агентов по пассивному протоколу Zabbix.
type Poller struct {
	TLS     *tls.Config
	timeout time.Duration
}

func New(timeout time.Duration) *Poller {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &Poller{timeout: timeout}
}

// Poll собирает значение одного элемента данных с агента указанного хоста.
func (p *Poller) Poll(ctx context.Context, endpoint string, item *proxyv1.ProxyItem) (model.Value, error) {
	var params struct {
		Format string `json:"agent_format"`
	}
	if item.GetParams() != "" {
		if err := json.Unmarshal([]byte(item.GetParams()), &params); err != nil {
			return model.Value{}, err
		}
	}
	format, err := protocol.ParseFormat(params.Format)
	if err != nil {
		return model.Value{}, err
	}
	value, err := get(ctx, endpoint, item.GetKey(), p.timeout, format, p.TLS)
	if err != nil {
		return model.Value{}, err
	}
	now := time.Now()
	return model.Value{Key: item.GetKey(), Value: value, Clock: now.Unix(), NS: int64(now.Nanosecond())}, nil
}

func get(ctx context.Context, addr, key string, timeout time.Duration, format protocol.Format, tlsCfg *tls.Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	raw := conn
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	if tlsCfg != nil {
		secure := tls.Client(conn, tlsCfg)
		if err := secure.HandshakeContext(ctx); err != nil {
			return "", err
		}
		conn = secure
	}
	return format.Poll(conn, key, timeout, spool.MaxRecord+1)
}
