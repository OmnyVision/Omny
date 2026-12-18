package ingest

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"expvar"

	"math"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"omny.dev/logs/internal/snapshot"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
	proxy "omny.dev/proto/proxy/v1"
)

type transportIdentity struct{}

func intValue(n int64) *expvar.Int { v := new(expvar.Int); v.Set(n); return v }
func (s *Service) acquire() bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		metrics.Add("busy", 1)
		return false
	}
}
func (s *Service) ServeTCP(ctx context.Context, lis net.Listener) error {
	var clients sync.WaitGroup
	defer clients.Wait()
	for {
		c, err := lis.Accept()
		if err != nil {
			return err
		}
		if !s.acquire() {
			c.Close()
			continue
		}
		clients.Add(1)
		go func() {
			defer clients.Done()
			defer func() { <-s.slots }()
			defer c.Close()
			c.SetDeadline(time.Now().Add(Deadline))
			tlsConn, ok := c.(*tls.Conn)
			if !ok || tlsConn.HandshakeContext(ctx) != nil {
				return
			}
			reader := bufio.NewReader(c)
			format, err := protocol.Detect(reader)
			if err != nil {
				return
			}
			reply := protocol.Reply{Writer: c, Format: format}
			body, err := format.Read(reader, MaxBytes)
			var req struct {
				Request string               `json:"request"`
				Host    string               `json:"host"`
				BatchID string               `json:"batch_id"`
				Data    []*protocol.LogEntry `json:"data"`
			}
			identity := snapshot.VerifiedIdentity(tlsConn.ConnectionState())
			ctx := context.WithValue(ctx, transportIdentity{}, identity)
			if err == nil {
				err = json.Unmarshal(body, &req)
			}
			if err == nil && req.Request == "log namespace" && s.autonomous && s.ownership != nil {
				d := s.local.ResolveLocal(ctx, &pb.Source{Name: req.Host, Fingerprint: protocol.VerifiedFingerprint(tlsConn.ConnectionState())}, identity)
				if d.Category == snapshot.Known && !d.Deleted {
					reply.JSON(protocol.LogPermit{Namespace: s.ownership.Namespace, Until: d.Until.UnixMilli()})
					metrics.Add("namespace_issued", 1)
					return
				}
			}
			if err != nil || req.Request != "log data" || req.Data == nil || len(req.Data) > MaxRows {
				reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid log data"})
				return
			}
			entries := make([]protocol.LogEntry, len(req.Data))
			for i, entry := range req.Data {
				if entry == nil {
					reply.JSON(protocol.InfoResponse{Response: "failed", Info: "invalid log record"})
					return
				}
				entries[i] = *entry
			}
			ack, err := s.write(ctx, &pb.Source{Name: req.Host, Fingerprint: protocol.VerifiedFingerprint(tlsConn.ConnectionState())}, req.BatchID, entries)
			if err != nil {
				ack.InfoResponse = protocol.InfoResponse{Response: "failed", Info: "invalid log batch"}
			}
			reply.JSON(ack.InfoResponse)
		}()
	}
}
func caller(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return ""
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return ""
	}
	return protocol.VerifiedFingerprint(info.State)
}
func (s *Service) WriteProxy(ctx context.Context, b *proxy.ProxyData) (*proxy.SendDataResponse, error) {
	if p, ok := peer.FromContext(ctx); ok {
		if info, ok := p.AuthInfo.(credentials.TLSInfo); ok {
			ctx = context.WithValue(ctx, transportIdentity{}, snapshot.VerifiedIdentity(info.State))
		}
	}
	return s.grpcBatch(ctx, b, caller(ctx), true)
}
func (s *Service) Forward(ctx context.Context, r *pb.ForwardRequest) (*proxy.SendDataResponse, error) {
	if s.adapter == "" || caller(ctx) != s.adapter {
		return nil, status.Error(codes.PermissionDenied, "adapter identity required")
	}
	return s.grpcBatch(ctx, r.Batch, r.Fingerprint, r.Proxied)
}
func (s *Service) grpcBatch(ctx context.Context, b *proxy.ProxyData, id string, proxied bool) (*proxy.SendDataResponse, error) {
	if !s.acquire() {
		return nil, status.Error(codes.ResourceExhausted, "receiver busy")
	}
	defer func() { <-s.slots }()
	// Forward wraps the same bounded payload in a fingerprint and source flag.
	if proto.Size(b) > MaxBytes {
		return nil, status.Error(codes.ResourceExhausted, "batch limit exceeded")
	}
	if b == nil || len(b.Values) != 0 || len(b.Logs) > MaxRows || b.Hostid > math.MaxInt64 || proxied && (b.Hostid == 0 || b.ConfigId == "" || id == "") {
		return nil, status.Error(codes.InvalidArgument, "invalid log batch")
	}
	entries := make([]protocol.LogEntry, len(b.Logs))
	for i, r := range b.Logs {
		if r == nil {
			return nil, status.Error(codes.InvalidArgument, "missing log")
		}
		entries[i] = protocol.LogEntry{SampleID: r.SampleId, Host: b.Host, Source: r.Source, Severity: r.Severity, Message: r.Message, Clock: r.Clock, NS: r.Ns}
	}
	ack, err := s.write(ctx, &pb.Source{Name: b.Host, Hostid: int64(b.Hostid), ConfigId: b.ConfigId, Proxied: proxied, Fingerprint: id}, b.BatchId, entries)
	if err != nil {
		return nil, err
	}
	resp := &proxy.SendDataResponse{Success: ack.Response == "success", Info: ack.Info, BatchId: ack.BatchID}
	resp.Processed, resp.Failed, resp.Total = ack.processed, ack.failed, ack.processed+ack.failed
	for _, r := range ack.Results {
		resp.Results = append(resp.Results, &proxy.SampleResult{SampleId: r.SampleID, Status: proxy.SampleResult_Status(proxy.SampleResult_Status_value[r.Status]), Reason: r.Reason})
	}
	return resp, nil
}
