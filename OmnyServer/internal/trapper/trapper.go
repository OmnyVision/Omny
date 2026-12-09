package trapper

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/pkg/protocol"
	proxy "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// AutoRegisterFunc автоматически регистрирует активного агента и возвращает хост.
type AutoRegisterFunc func(ctx context.Context, hostname, metadata string) (model.Host, bool, error)

// Trapper принимает активные проверки, данные агентов и данные отправителей.
type Trapper struct {
	sources   map[string][]string
	cache     *cache.Config
	writer    *history.Writer
	store     store.Store
	log       zerolog.Logger
	autoReg   AutoRegisterFunc
	tlsConfig *tls.Config
}

func New(c *cache.Config, w *history.Writer, log zerolog.Logger) *Trapper {
	return &Trapper{cache: c, writer: w, log: log}
}

// SetStore подключает store (для перезагрузки кеша после авторегистрации).
func (t *Trapper) SetStore(st store.Store) { t.store = st }

// Настройка прав записи для удостоверений агентов.
func (t *Trapper) SetSources(sources map[string][]string) { t.sources = sources }

// SetTLSConfig подключает TLS (PSK/cert) для приёма активных агентов.
func (t *Trapper) SetTLSConfig(cfg *tls.Config) { t.tlsConfig = cfg }

// SetAutoRegister подключает колбэк авторегистрации (необязательный).
func (t *Trapper) SetAutoRegister(fn AutoRegisterFunc) { t.autoReg = fn }

// Serve слушает addr, пока ctx не будет отменён.
func (t *Trapper) Serve(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			t.log.Warn().Err(err).Msg("trapper accept failed")
			continue
		}

		// TLS-обёртка (PSK/cert) для активных агентов.
		if t.tlsConfig != nil {
			tlsConn := tls.Server(conn, t.tlsConfig)
			_ = tlsConn.SetDeadline(time.Now().Add(10 * time.Second))
			if err := tlsConn.Handshake(); err != nil {
				t.log.Debug().Err(err).Msg("trapper tls handshake failed")
				_ = tlsConn.Close()
				continue
			}
			conn = tlsConn
		}

		if !t.writer.Acquire() {
			conn.SetDeadline(time.Now().Add(100 * time.Millisecond))
			if format, err := protocol.Detect(bufio.NewReader(conn)); err == nil {
				(protocol.Reply{Writer: conn, Format: format}).JSON(protocol.InfoResponse{Response: "failed", Info: "receiver busy"})
			}
			conn.Close()
			continue
		}
		go func(conn net.Conn) {
			defer t.writer.Release()
			interrupt := context.AfterFunc(ctx, func() { conn.Close() })
			defer interrupt()
			t.handle(conn)
		}(conn)
	}
}

func (t *Trapper) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	reader := bufio.NewReader(conn)
	format, err := protocol.Detect(reader)
	if err != nil {
		return
	}
	reply := protocol.Reply{Writer: conn, Format: format}
	line, err := format.Read(reader, history.MaxBytes)
	if err != nil {
		t.log.Debug().Err(err).Msg("read trapper request")
		if errors.Is(err, protocol.ErrMessageSize) {
			reply.JSON(protocol.InfoResponse{Response: "failed", Info: "request too large"})
		}
		return
	}

	if !protocol.IsJSON(line) {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid request"})
		return
	}

	var raw struct {
		Request string `json:"request"`
	}
	if err := json.Unmarshal(line, &raw); err != nil {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid json"})
		return
	}

	switch protocol.ParseRequestType(raw.Request) {
	case protocol.RequestActiveChecks:
		t.handleActiveChecks(reply, line)
	case protocol.RequestAgentData, protocol.RequestSenderData, protocol.RequestLogData:
		t.handleData(conn, reply, line, raw.Request)
	default:
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "unknown request"})
	}
}

func (t *Trapper) handleActiveChecks(reply protocol.Reply, line []byte) {
	var req protocol.ActiveChecksRequest
	if err := json.Unmarshal(line, &req); err != nil {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid request"})
		return
	}

	host, ok := t.cache.HostByName(req.Host)
	if !ok && t.autoReg != nil {
		var created bool
		host, created, _ = t.autoReg(context.Background(), req.Host, req.HostMetadata)
		if created {
			// Перезагружаем кеш, чтобы стали видны элементы нового хоста.
			_ = t.cache.Reload(context.Background(), t.store)
		}
		ok = created
	}
	if !ok {
		reply.JSON(protocol.ActiveChecksResponse{SupportsLogResults: true, SupportsSampleResults: true, Response: "success", Data: []protocol.ActiveCheckItem{}})
		return
	}

	data := make([]protocol.ActiveCheckItem, 0)
	for _, it := range t.cache.ItemsByHost(host.HostID) {
		if it.Type == model.ItemTypeAgentActive && it.Status == 0 {
			entry := protocol.ActiveCheckItem{Key: it.Key, Delay: it.Delay}
			if reply.Format == protocol.ZBXD {
				entry.ItemID = it.ItemID
			}
			data = append(data, entry)
		}
	}
	reply.JSON(protocol.ActiveChecksResponse{SupportsLogResults: true, SupportsSampleResults: true, Response: "success", Data: data})
}

// Приём данных агента, sender и журналов ВМ до фиксации всей партии.
func (t *Trapper) handleData(conn net.Conn, reply protocol.Reply, line []byte, kind string) {
	var tlsState *tls.ConnectionState
	if tc, ok := conn.(*tls.Conn); ok {
		state := tc.ConnectionState()
		tlsState = &state
	}
	allowed, ok := history.AllowedHosts(t.sources, tlsState)
	if !ok {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "unauthorized source"})
		return
	}
	var req struct {
		BatchID string                           `json:"batch_id"`
		Host    string                           `json:"host"`
		Data    history.Records[json.RawMessage] `json:"data"`
	}
	if err := json.Unmarshal(line, &req); err != nil || req.Data == nil || len(req.Data) > history.MaxSamples {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid batch"})
		return
	}
	samples := make([]store.Sample, 0, len(req.Data))
	wire := make(map[*model.LogEntry]history.WireLog)
	for _, raw := range req.Data {
		if len(raw) == 0 || raw[0] != '{' {
			reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid record"})
			return
		}
		if kind == string(protocol.RequestLogData) {
			var d protocol.LogEntry
			if err := json.Unmarshal(raw, &d); err != nil {
				reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid log"})
				return
			}
			s := history.VMLog(t.cache, req.Host, d)
			wire[s.Log] = history.WireLog{Source: history.LogSource{Host: req.Host}, Entry: &proxy.ProxyLog{SampleId: d.SampleID, Clock: d.Clock, Ns: d.NS, Source: d.Source, Severity: d.Severity, Message: d.Message}}
			samples = append(samples, s)
		} else {
			var d protocol.AgentData
			if err := json.Unmarshal(raw, &d); err != nil {
				reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid metric"})
				return
			}
			if d.Host == "" {
				d.Host = req.Host
			}
			var itemID uint64
			if d.ItemID != 0 && reply.Format == protocol.ZBXD && kind == string(protocol.RequestAgentData) {
				item, exists := t.cache.Item(d.ItemID)
				host, known := t.cache.HostByName(req.Host)
				if !exists || !known || host.Status != 0 || host.HostID != item.HostID || item.Type != model.ItemTypeAgentActive || item.Status != 0 || (d.Key != "" && d.Key != item.Key) {
					reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid active item for host"})
					return
				}
				itemID = d.ItemID
			}
			d.ItemID = 0 // Address is verified separately from the immutable payload.
			s := history.Metric(t.cache, d, 0, itemID)
			if req.Host != "" && d.Host != req.Host {
				s.Reason = "source_mismatch"
			}
			samples = append(samples, s)
		}
	}
	for i := range samples {
		history.Authorize(&samples[i], allowed)
	}
	var fingerprint string
	if tlsState != nil {
		fingerprint = protocol.VerifiedFingerprint(*tlsState)
	}
	ack, err := t.writer.WriteRouted(context.Background(), req.BatchID, samples, wire, fingerprint, false)
	if err != nil {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: err.Error()})
		return
	}
	reply.JSON(ack.InfoResponse)
}
