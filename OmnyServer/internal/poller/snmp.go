package poller

import (
	"context"
	"crypto/tls"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	gatewayv1 "omny.dev/proto/gateway/v1"

	"omny.dev/server/internal/model"
)

// SNMPCollector реализует тип элемента 1 (SNMP) через omny-gateway gRPC.
type SNMPCollector struct {
	addr      string
	tlsConfig *tls.Config

	mu   sync.Mutex
	conn *grpc.ClientConn
}

func NewSNMPCollector(addr string) *SNMPCollector {
	return &SNMPCollector{addr: addr}
}

// SetTLSConfig подключает mTLS для соединения с omny-gateway.
func (c *SNMPCollector) SetTLSConfig(cfg *tls.Config) { c.tlsConfig = cfg }

func (c *SNMPCollector) Type() int { return model.ItemTypeSNMP }

func (c *SNMPCollector) Collect(ctx context.Context, item model.Item, host model.Host) (CollectResult, error) {
	oid, _ := item.Params["oid"].(string)
	if strings.TrimSpace(oid) == "" {
		return CollectResult{ErrorClass: "config"}, errors.New("snmp item requires params.oid")
	}

	target := host.Name
	if v, _ := item.Params["host"].(string); v != "" {
		target = v
	}

	req := &gatewayv1.SNMPRequest{
		Host:          target,
		Port:          int32Param(item.Params, "port", 161),
		Version:       stringParam(item.Params, "version", "v2c"),
		Community:     stringParam(item.Params, "community", "public"),
		Oid:           oid,
		Mode:          stringParam(item.Params, "mode", "get"),
		Username:      stringParam(item.Params, "username", ""),
		SecurityLevel: stringParam(item.Params, "security_level", ""),
		AuthProtocol:  stringParam(item.Params, "auth_protocol", ""),
		AuthPassword:  stringParam(item.Params, "auth_password", ""),
		PrivProtocol:  stringParam(item.Params, "priv_protocol", ""),
		PrivPassword:  stringParam(item.Params, "priv_password", ""),
	}

	client, err := c.client()
	if err != nil {
		return CollectResult{Retryable: true, ErrorClass: "network"}, err
	}
	resp, err := client.CollectSNMP(ctx, req)
	if err != nil {
		c.reset()
		return CollectResult{Retryable: true, ErrorClass: "network"}, err
	}
	if !resp.GetSuccess() {
		return CollectResult{ErrorClass: "config"}, errors.New(resp.GetError())
	}
	return CollectResult{
		Value:     resp.GetValue(),
		ValueType: item.ValueType,
		Timestamp: time.Now().Unix(),
	}, nil
}

func (c *SNMPCollector) client() (gatewayv1.GatewayServiceClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		return gatewayv1.NewGatewayServiceClient(c.conn), nil
	}
	var creds credentials.TransportCredentials = insecure.NewCredentials()
	if c.tlsConfig != nil {
		creds = credentials.NewTLS(c.tlsConfig)
	}
	conn, err := grpc.NewClient(c.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		return nil, err
	}
	c.conn = conn
	return gatewayv1.NewGatewayServiceClient(conn), nil
}

func (c *SNMPCollector) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

func stringParam(params map[string]any, key, def string) string {
	if v, ok := params[key].(string); ok && v != "" {
		return v
	}
	return def
}

func int32Param(params map[string]any, key string, def int32) int32 {
	switch v := params[key].(type) {
	case float64:
		return int32(v)
	case int:
		return int32(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return int32(n)
		}
	}
	return def
}
