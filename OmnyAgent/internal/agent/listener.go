package agent

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	"omny.dev/agent/internal/version"
	"omny.dev/pkg/protocol"
)

// maxRequestSize — максимальный размер одного protocol-запроса (байт).
const maxRequestSize = 64 * 1024

// Listener обслуживает пассивные проверки на порту агента (10050).
type Listener struct {
	registry *plugin.Registry
	cfg      config.Config
	log      zerolog.Logger
	sem      chan struct{}
}

func NewListener(reg *plugin.Registry, cfg config.Config, log zerolog.Logger) *Listener {
	return &Listener{
		registry: reg,
		cfg:      cfg,
		log:      log,
		sem:      make(chan struct{}, 256), // лимит одновременных соединений
	}
}

// Serve слушает addr до отмены ctx.
func (l *Listener) Serve(ctx context.Context, addr string) error {
	tlsCfg, err := serverTLSConfig(l.cfg)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	handshakeTimeout := time.Duration(l.cfg.Timeout) * time.Second
	if handshakeTimeout <= 0 {
		handshakeTimeout = 3 * time.Second
	}

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			l.log.Warn().Err(err).Msg("listener accept failed")
			continue
		}

		// TLS-обёртка (PSK/cert) для пассивных проверок.
		if tlsCfg != nil {
			tlsConn := tls.Server(conn, tlsCfg)
			_ = tlsConn.SetDeadline(time.Now().Add(handshakeTimeout))
			if err := tlsConn.Handshake(); err != nil {
				l.log.Debug().Err(err).Msg("tls handshake failed")
				_ = tlsConn.Close()
				continue
			}
			conn = tlsConn
		}

		// Ограничение числа одновременных соединений.
		select {
		case l.sem <- struct{}{}:
			go func() {
				defer func() { <-l.sem }()
				l.handle(conn)
			}()
		default:
			// Лимит исчерпан — закрываем соединение без обработки.
			_ = conn.Close()
		}
	}
}

func (l *Listener) handle(conn net.Conn) {
	defer conn.Close()
	timeout := time.Duration(l.cfg.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))

	// Ограничение размера входящего запроса.
	r := bufio.NewReader(conn)
	format, err := protocol.Detect(r)
	if err != nil {
		return
	}
	line, err := format.Read(r, maxRequestSize)
	if err != nil {
		l.log.Debug().Err(err).Msg("read passive request")
		return
	}
	reply := protocol.Reply{Writer: conn, Format: format}
	if protocol.IsJSON(line) {
		var req protocol.PassiveRequest
		if err := json.Unmarshal(line, &req); err != nil {
			reply.JSON(protocol.PassiveResponse{Response: protocol.NotSupportedPrefix + ": invalid request"})
			return
		}
		if format == protocol.ZBXD && req.Request == "passive checks" {
			var checks protocol.CheckRequest
			result := protocol.CheckResponse{Version: version.Version, Variant: 2}
			if err := json.Unmarshal(line, &checks); err != nil || len(checks.Data) != 1 {
				result.Data = []protocol.CheckResult{{Error: "expected one passive check"}}
			} else {
				value := l.execute(checks.Data[0].Key)
				entry := protocol.CheckResult{Value: &value}
				if protocol.IsNotSupported(value) {
					entry = protocol.CheckResult{Error: value}
				}
				result.Data = []protocol.CheckResult{entry}
			}
			reply.JSON(result)
			return
		}
		reply.JSON(protocol.PassiveResponse{Response: l.execute(req.Request)})
		return
	}

	// Простой протокол (агенты младше 3.4): отвечаем обычным значением.
	_ = format.Write(conn, []byte(l.execute(string(line))))
}

func (l *Listener) execute(key string) string {
	if !l.allowed(key) {
		return protocol.NotSupportedPrefix + ": Key is not allowed."
	}
	value, err := l.registry.Execute(key)
	if err != nil {
		return protocol.NotSupportedPrefix + ": " + err.Error()
	}
	return value
}

// allowed применяет правила AllowKey/DenyKey.
func (l *Listener) allowed(key string) bool {
	for _, pattern := range l.cfg.DenyKey {
		if plugin.MatchKey(pattern, key) {
			return false
		}
	}
	if len(l.cfg.AllowKey) == 0 {
		return true
	}
	for _, pattern := range l.cfg.AllowKey {
		if plugin.MatchKey(pattern, key) {
			return true
		}
	}
	return false
}
