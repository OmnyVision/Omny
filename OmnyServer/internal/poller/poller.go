package poller

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/metrics"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/preproc"
)

// CollectError — ошибка сбора с классификацией retryable и классом.
type CollectError struct {
	Err       error
	Retryable bool
	Class     string
}

func (e *CollectError) Error() string { return e.Err.Error() }
func (e *CollectError) Unwrap() error { return e.Err }

// Poller опрашивает элементы поддерживаемых типов (agent, simple, internal,
// http, calculated, aggregate, dependent).
type Poller struct {
	timeout    time.Duration
	metrics    *metrics.Registry
	registry   *Registry
	stateStore preproc.StateStore
	agentTLS   *tls.Config
	gatewayTLS *tls.Config
}

// NewPoller создаёт опросчик с заданным таймаутом на запрос и доступом к истории
// (для calculated/aggregate/dependent). reader может быть nil — тогда эти типы
// недоступны. gatewayAddr (gRPC omny-gateway) включает SNMP-коллектор.
// stateStore (может быть nil) обеспечивает персистентность stateful-шагов предобработки.
func NewPoller(timeout time.Duration, reader HistoryReader, gatewayAddr string, stateStore preproc.StateStore) *Poller {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	cols := []Collector{NewHTTPCollector()}
	if reader != nil {
		cols = append(cols,
			NewCalculatedCollector(reader),
			NewAggregateCollector(reader),
			NewDependentCollector(reader),
		)
	}
	if gatewayAddr != "" {
		cols = append(cols, NewSNMPCollector(gatewayAddr))
	}
	return &Poller{timeout: timeout, registry: NewRegistry(cols...), stateStore: stateStore}
}

// SetMetrics подключает реестр метрик (необязательно, для внутренних элементов).
func (p *Poller) SetMetrics(m *metrics.Registry) { p.metrics = m }

// SetAgentTLSConfig подключает TLS (PSK/cert) для пассивных проверок агентов.
func (p *Poller) SetAgentTLSConfig(cfg *tls.Config) { p.agentTLS = cfg }

// SetGatewayTLSConfig подключает mTLS для соединения с omny-gateway (SNMP/JMX).
func (p *Poller) SetGatewayTLSConfig(cfg *tls.Config) {
	p.gatewayTLS = cfg
	if c, ok := p.registry.Get(model.ItemTypeSNMP); ok {
		if snmp, ok := c.(*SNMPCollector); ok {
			snmp.SetTLSConfig(cfg)
		}
	}
}

func (p *Poller) Poll(ctx context.Context, host model.Host, item model.Item) (model.HistoryValue, error) {
	hv, err := p.collectValue(ctx, host, item)
	if err != nil {
		return model.HistoryValue{}, err
	}
	if len(item.Preprocessing) > 0 {
		out, err := p.applyPreprocessing(ctx, item, hv.Value, hv.Clock)
		if err != nil {
			return model.HistoryValue{}, err
		}
		hv.Value = out
	}
	return hv, nil
}

// collectValue собирает сырое значение элемента (до предобработки).
func (p *Poller) collectValue(ctx context.Context, host model.Host, item model.Item) (model.HistoryValue, error) {
	var (
		value string
		err   error
	)
	switch item.Type {
	case model.ItemTypeAgent:
		client := NewAgentClient(net.JoinHostPort(host.Name, "10050"), p.timeout)
		if raw, ok := item.Params["agent_format"]; ok {
			name, ok := raw.(string)
			if !ok {
				return model.HistoryValue{}, fmt.Errorf("agent_format must be a string")
			}
			if err := client.SetFormat(name); err != nil {
				return model.HistoryValue{}, err
			}
		}
		client.SetTLSConfig(p.agentTLS)
		value, err = client.Get(ctx, item.Key)
	case model.ItemTypeSimple:
		value, err = p.simpleCheck(ctx, item.Key)
	case model.ItemTypeInternal:
		value, err = p.internalValue(item.Key)
	default:
		return p.collect(ctx, host, item)
	}
	if err != nil {
		return model.HistoryValue{}, err
	}
	// Пропускаем неподдерживаемые значения (ZBX_NOTSUPPORTED), не сохраняя их.
	if protocol.IsNotSupported(value) {
		return model.HistoryValue{}, fmt.Errorf("unsupported value: %s", value)
	}

	now := time.Now()
	return model.HistoryValue{
		ItemID:    item.ItemID,
		Clock:     now.Unix(),
		NS:        int64(now.Nanosecond()),
		ValueType: item.ValueType,
		Value:     value,
	}, nil
}

// applyPreprocessing применяет цепочку предобработки к собранному значению.
func (p *Poller) applyPreprocessing(ctx context.Context, item model.Item, value string, ts int64) (string, error) {
	chain := make(preproc.Chain, len(item.Preprocessing))
	for i, s := range item.Preprocessing {
		chain[i] = preproc.Step{Type: s.Type, Params: s.Params}
	}
	return chain.ApplyContext(ctx, item.ItemID, p.stateStore, value, ts)
}

// collect делегирует сбор коллектору из реестра (новые типы элементов).
func (p *Poller) collect(ctx context.Context, host model.Host, item model.Item) (model.HistoryValue, error) {
	c, ok := p.registry.Get(item.Type)
	if !ok {
		return model.HistoryValue{}, fmt.Errorf("unsupported item type %d", item.Type)
	}
	res, err := c.Collect(ctx, item, host)
	if err != nil {
		return model.HistoryValue{}, &CollectError{Err: err, Retryable: res.Retryable, Class: res.ErrorClass}
	}
	valueType := item.ValueType
	if res.ValueType != 0 {
		valueType = res.ValueType
	}
	clock := res.Timestamp
	if clock == 0 {
		clock = time.Now().Unix()
	}
	return model.HistoryValue{
		ItemID:    item.ItemID,
		Clock:     clock,
		ValueType: valueType,
		Value:     res.Value,
	}, nil
}

// simpleCheck проверяет TCP-порт и возвращает "1", если порт открыт, иначе "0".
func (p *Poller) simpleCheck(ctx context.Context, key string) (string, error) {
	name, params := parseKey(key)
	var host, port string
	switch name {
	case "net.tcp.port":
		if len(params) >= 2 {
			host, port = params[0], params[1]
		}
	case "net.tcp.service":
		if len(params) >= 3 {
			host, port = params[1], params[2]
		}
	}
	if host == "" || port == "" {
		return "", fmt.Errorf("invalid simple check key %q", key)
	}

	d := net.Dialer{Timeout: p.timeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return "0", nil
	}
	_ = conn.Close()
	return "1", nil
}

// internalValue возвращает значение внутренней метрики (omny[...]).
func (p *Poller) internalValue(key string) (string, error) {
	name, params := parseKey(key)
	if name != "omny" || len(params) == 0 {
		return "", fmt.Errorf("invalid internal key %q", key)
	}

	switch params[0] {
	case "values":
		if len(params) > 1 && params[1] == "processed" {
			return strconv.FormatInt(p.metricsValue(p.metrics.ValuesProcessed), 10), nil
		}
	case "polls":
		if len(params) > 1 && params[1] == "failed" {
			return strconv.FormatInt(p.metricsValue(p.metrics.PollsFailed), 10), nil
		}
	}
	// размер очереди и занятость опросчиков пока не отслеживаются.
	return "0", nil
}

func (p *Poller) metricsValue(fn func() int64) int64 {
	if p.metrics == nil {
		return 0
	}
	return fn()
}

// parseKey разбивает ключ элемента на имя и параметры.
func parseKey(key string) (string, []string) {
	open := strings.IndexByte(key, '[')
	if open < 0 || !strings.HasSuffix(key, "]") {
		return key, nil
	}
	name := key[:open]
	raw := key[open+1 : len(key)-1]
	if raw == "" {
		return name, nil
	}
	parts := strings.Split(raw, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return name, parts
}
