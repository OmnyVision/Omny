package trapper

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/pkg/protocol"
	"omny.dev/proxy/internal/model"
	"omny.dev/proxy/internal/schedule"
	"omny.dev/proxy/internal/spool"
)

// Trapper складывает активные данные в spool для последующей пересылки.
type Trapper struct {
	TLS   *tls.Config
	spool *spool.Spool
	log   zerolog.Logger

	schedule *schedule.Schedule
}

func New(s *spool.Spool, checks *schedule.Schedule, log zerolog.Logger) *Trapper {
	return &Trapper{spool: s, schedule: checks, log: log}
}

// Serve слушает addr до отмены ctx.
func (t *Trapper) Serve(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if t.TLS != nil {
		ln = tls.NewListener(ln, t.TLS)
	}
	var handlers sync.WaitGroup
	defer handlers.Wait()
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
		handlers.Go(func() { stop := context.AfterFunc(ctx, func() { conn.Close() }); defer stop(); t.Handle(conn) })
	}
}

// Обработка одного соединения агента с ограничением времени и размера запроса.
func (t *Trapper) Handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	reader := bufio.NewReader(conn)
	format, err := protocol.Detect(reader)
	if err != nil {
		return
	}
	reply := protocol.Reply{Writer: conn, Format: format}
	line, err := format.Read(reader, 4<<20)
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
	case protocol.RequestLogData:
		t.handleLogs(reply, line)
	case protocol.RequestAgentData:
		t.handleData(reply, line)
	case protocol.RequestSenderData:
		t.handleData(reply, line)
	default:
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "unknown request"})
	}
}

// handleActiveChecks возвращает агенту список активных проверок из конфигурации.
func (t *Trapper) handleActiveChecks(reply protocol.Reply, line []byte) {
	var req protocol.ActiveChecksRequest
	if err := json.Unmarshal(line, &req); err != nil {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid request"})
		return
	}
	data, ok := t.schedule.Active(req.Host)
	if !ok {
		reply.JSON(protocol.ActiveChecksResponse{Response: "failed"})
		return
	}
	if reply.Format == protocol.Line {
		for i := range data {
			data[i].ItemID = 0
		}
	}
	_, _, assigned, routed := t.schedule.LogHost(req.Host)
	reply.JSON(protocol.ActiveChecksResponse{SupportsLogResults: assigned && routed, Response: "success", SupportsSampleResults: true, Data: data})
}

func (t *Trapper) handleData(reply protocol.Reply, line []byte) {
	start := time.Now()
	var req protocol.AgentDataRequest
	if err := json.Unmarshal(line, &req); err != nil {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid request"})
		return
	}
	seen := make(map[string]bool)
	for _, v := range req.Data {
		if len(v.SampleID) > 128 || strings.ContainsRune(v.SampleID, 0) || strings.TrimSpace(v.SampleID) != v.SampleID || (req.BatchID == "") != (v.SampleID == "") || v.SampleID != "" && seen[v.SampleID] {
			reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid batch or sample ID"})
			return
		}
		seen[v.SampleID] = true
	}
	resp := protocol.InfoResponse{BatchID: req.BatchID, Response: "success"}
	processed := 0
	for _, d := range req.Data {
		if d.Host == "" {
			d.Host = req.Host
		}
		c, ok := t.schedule.Lookup(d.Host, d.Key)
		if d.ItemID != 0 && reply.Format == protocol.ZBXD && req.Request == string(protocol.RequestAgentData) {
			c, ok = t.schedule.LookupActiveID(req.Host, d.ItemID)
			ok = ok && d.Host == req.Host && (d.Key == "" || d.Key == c.Item.Key)
			if ok {
				d.Key = c.Item.Key
			}
		}
		r := protocol.SampleResult{SampleID: d.SampleID, Status: "retry", Reason: "assignment_unavailable"}
		if ok {
			if d.Clock == 0 && d.SampleID == "" {
				now := time.Now()
				d.Clock = now.Unix()
				d.NS = int64(now.Nanosecond())
			}
			v := model.Value{SampleID: d.SampleID, Key: d.Key, Value: d.Value, Clock: d.Clock, NS: d.NS, LastLogSize: d.LastLogSize, Mtime: d.Mtime, LogEventID: int32(d.LogEventID), Severity: int32(d.Severity), Source: d.Source, Timestamp: d.Timestamp}
			if d.Clock <= 0 {
				r.Status = "rejected"
				r.Reason = "missing_clock"
			} else if d.NS < 0 || d.NS >= 1e9 || d.LogEventID < math.MinInt32 || d.LogEventID > math.MaxInt32 || d.Severity < math.MinInt32 || d.Severity > math.MaxInt32 {
				r.Status = "rejected"
				r.Reason = "invalid_value"
			} else if err := t.spool.Append(c.Entry(v)); err != nil {
				r.Reason = "spool_unavailable"
				if errors.Is(err, spool.ErrOversize) {
					r.Status = "rejected"
					r.Reason = "record_too_large"
				}
				t.log.Warn().Err(err).Msg("spool append failed")
			} else {
				processed++
				r.Status = "stored"
				r.Reason = ""
			}
		}
		if d.SampleID != "" {
			resp.Results = append(resp.Results, r)
		}
	}
	if processed < len(req.Data) && req.BatchID == "" {
		resp.Response = "failed"
	}
	resp.Info = fmt.Sprintf("processed: %d; failed: %d; total: %d; seconds spent: %.4f", processed, len(req.Data)-processed, len(req.Data), time.Since(start).Seconds())
	reply.JSON(resp)
}

func (t *Trapper) handleLogs(reply protocol.Reply, line []byte) {
	var req protocol.LogDataRequest
	if err := json.Unmarshal(line, &req); err != nil || req.Host == "" || req.BatchID == "" || len(req.Data) > 256 {
		reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid log batch"})
		return
	}
	seen := map[string]bool{}
	for _, l := range req.Data {
		if l.SampleID == "" || len(l.SampleID) > 128 || strings.TrimSpace(l.SampleID) != l.SampleID || strings.ContainsRune(l.SampleID, 0) || seen[l.SampleID] {
			reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid log ID"})
			return
		}
		seen[l.SampleID] = true
	}
	host, version, assigned, routed := t.schedule.LogHost(req.Host)
	ack := protocol.InfoResponse{BatchID: req.BatchID, Response: "success"}
	for _, l := range req.Data {
		r := protocol.SampleResult{SampleID: l.SampleID, Status: "retry", Reason: "assignment_unavailable"}
		if assigned && !routed {
			r.Reason = "log_route_unavailable"
		}
		if assigned && routed {
			if l.Host != "" && l.Host != req.Host {
				r.Status = "rejected"
				r.Reason = "source_mismatch"
			} else if l.Clock <= 0 || l.NS < 0 || l.NS >= 1e9 || l.Source == "" {
				r.Status = "rejected"
				r.Reason = "invalid_value"
			} else {
				l.Host = req.Host
				err := t.spool.Append(model.Entry{Host: l.Host, HostID: host, ConfigID: version, Log: &l, Value: model.Value{SampleID: l.SampleID}})
				if err == nil {
					r.Status = "stored"
					r.Reason = ""
				} else if errors.Is(err, spool.ErrOversize) {
					r.Status = "rejected"
					r.Reason = "record_too_large"
				} else {
					r.Reason = "spool_unavailable"
				}
			}
		}
		ack.Results = append(ack.Results, r)
	}
	reply.JSON(ack)
}
