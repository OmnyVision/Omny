package agent

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"sync"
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

// Listen opens the passive socket after validating its TLS configuration.
func (l *Listener) Listen(addr string) (net.Listener, error) {
	cfg, err := serverTLSConfig(l.cfg)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if cfg != nil {
		return tls.NewListener(ln, cfg), nil
	}
	return ln, nil
}

// trustedPeer checks the TCP peer against Server before reading any application data.
func (l *Listener) trustedPeer(ctx context.Context, ip netip.Addr, resolver *net.Resolver) bool {
	ip = ip.Unmap()
	var names []string
	for _, entry := range strings.Split(l.cfg.Server, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil {
			if prefix.Contains(ip) {
				return true
			}
			continue
		}
		if addr, err := netip.ParseAddr(entry); err == nil {
			if addr.Unmap() == ip {
				return true
			}
			continue
		}
		names = append(names, entry)
	}
	for _, entry := range names {
		ips, err := resolver.LookupNetIP(ctx, "ip", entry)
		if err == nil {
			for _, addr := range ips {
				if addr.Unmap() == ip {
					return true
				}
			}
		}
	}
	return false
}

func (l *Listener) Serve(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var handlers sync.WaitGroup
	defer handlers.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	defer ln.Close()
	timeout := time.Duration(l.cfg.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case l.sem <- struct{}{}:
			handlers.Go(func() {
				defer func() { <-l.sem }()
				defer conn.Close()
				ctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				closeOnCancel := context.AfterFunc(ctx, func() { conn.Close() })
				defer closeOnCancel()
				addr, ok := conn.RemoteAddr().(*net.TCPAddr)
				if !ok || !l.trustedPeer(ctx, addr.AddrPort().Addr(), net.DefaultResolver) {
					return
				}
				l.handle(ctx, conn)
			})
		default:
			conn.Close()
		}
	}
}
func (l *Listener) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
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
				check := checks.Data[0]
				if check.Timeout > 0 && int64(check.Timeout) <= int64((1<<63-1)/time.Second) {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, time.Duration(check.Timeout)*time.Second)
					defer cancel()
				}
				value := l.execute(ctx, check.Key)
				entry := protocol.CheckResult{Value: &value}
				if protocol.IsNotSupported(value) {
					entry = protocol.CheckResult{Error: value}
				}
				result.Data = []protocol.CheckResult{entry}
			}
			reply.JSON(result)
			return
		}
		reply.JSON(protocol.PassiveResponse{Response: l.execute(ctx, req.Request)})
		return
	}

	// Простой протокол (агенты младше 3.4): отвечаем обычным значением.
	_ = format.Write(conn, []byte(l.execute(ctx, string(line))))
}

func (l *Listener) execute(ctx context.Context, key string) string {
	if !l.allowed(key) {
		return protocol.NotSupportedPrefix + ": Key is not allowed."
	}
	value, err := l.registry.Execute(ctx, key)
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
