package grpcapi

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"sort"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"omny.dev/pkg/protocol"
	proxyv1 "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/config"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// ProxyServer реализует ProxyService.
type ProxyServer struct {
	bindings  map[string]config.ProxyBinding
	snapshots SnapshotStore
	sources   map[string][]string
	proxyv1.UnimplementedProxyServiceServer
	cache  *cache.Config
	writer *history.Writer
}

func NewProxyServer(c *cache.Config, w *history.Writer) *ProxyServer {
	return &ProxyServer{cache: c, writer: w}
}

// Настройка прав записи для удостоверений прокси.
func (s *ProxyServer) SetSources(sources map[string][]string) { s.sources = sources }

type SnapshotStore interface {
	AgentEndpoints(context.Context, []int64) (map[uint64]string, error)
	SaveProxySnapshot(context.Context, uint64, *proxyv1.ProxyConfig) error
	ProxySnapshot(context.Context, uint64, string) (*proxyv1.ProxyConfig, error)
}

func (s *ProxyServer) SetBindings(bindings map[string]config.ProxyBinding, snapshots SnapshotStore) {
	s.bindings = bindings
	s.snapshots = snapshots
}

func (s *ProxyServer) identity(ctx context.Context) (config.ProxyBinding, bool) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return config.ProxyBinding{}, false
	}
	tls, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(tls.State.VerifiedChains) == 0 || len(tls.State.VerifiedChains[0]) == 0 {
		return config.ProxyBinding{}, false
	}
	hash := sha256.Sum256(tls.State.VerifiedChains[0][0].Raw)
	binding := s.bindings[hex.EncodeToString(hash[:])]
	return binding, binding.ID > 0 && binding.Name != ""
}

// Выдача прокси сохранённого снимка его назначений.
func (s *ProxyServer) GetConfig(ctx context.Context, req *proxyv1.ProxyConfigRequest) (*proxyv1.ProxyConfig, error) {
	binding, ok := s.identity(ctx)
	if !ok || req.GetName() != binding.Name {
		return nil, status.Error(codes.PermissionDenied, "unknown proxy identity")
	}
	if s.snapshots == nil {
		return nil, status.Error(codes.Unavailable, "snapshot storage unavailable")
	}
	cfg := &proxyv1.ProxyConfig{SupportsSampleResults: s.writer != nil}
	formats := make(map[uint64]any)
	hosts, items := s.cache.Assignments()
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].HostID < hosts[j].HostID })
	for _, h := range hosts {
		if h.Status != 0 {
			continue
		}
		ph := &proxyv1.ProxyHost{Hostid: h.HostID, Name: h.Name, AcceptsLogs: req.SupportsLogs && h.ProxyID != nil && *h.ProxyID == binding.ID}
		for _, it := range items[h.HostID] {
			if it.Status != 0 || it.Collector(h) != binding.ID {
				continue
			}
			if it.Type != 0 && it.Type != 7 {
				return nil, status.Errorf(codes.FailedPrecondition, "unsupported assigned item %d type %d", it.ItemID, it.Type)
			}
			if it.Type == 0 {
				if format, ok := it.Params["agent_format"]; ok {
					formats[it.ItemID] = format
				}
			}
			ph.Items = append(ph.Items, &proxyv1.ProxyItem{
				Itemid:            it.ItemID,
				Key:               it.Key,
				Type:              int32(it.Type),
				Delay:             it.Delay,
				ValueType:         int32(it.ValueType),
				Params:            jsonString(it.Params),
				Headers:           jsonString(it.Headers),
				AuthRef:           it.AuthRef,
				Timeout:           int32(it.Timeout),
				Retries:           int32(it.Retries),
				MasterItemid:      uint64Ptr(it.MasterItemID),
				SecurityProfileId: uint64Ptr(it.SecurityProfileID),
			})
		}
		sort.Slice(ph.Items, func(i, j int) bool { return ph.Items[i].Itemid < ph.Items[j].Itemid })
		if ph.AcceptsLogs || len(ph.Items) > 0 {
			cfg.Hosts = append(cfg.Hosts, ph)
		}
	}
	var passiveHosts []int64
	for _, h := range cfg.Hosts {
		for _, it := range h.Items {
			if it.Type == 0 {
				passiveHosts = append(passiveHosts, int64(h.Hostid))
				break
			}
		}
	}
	endpoints, err := s.snapshots.AgentEndpoints(ctx, passiveHosts)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	for _, h := range cfg.Hosts {
		for _, it := range h.Items {
			if it.Type == 0 {
				endpoint := endpoints[h.Hostid]
				if endpoint == "" {
					endpoint = net.JoinHostPort(h.Name, "10050")
				}
				params := make(map[string]any)
				if format, ok := formats[it.Itemid]; ok {
					params["agent_format"] = format
				}
				params["agent_endpoint"] = endpoint
				it.Params = jsonString(params)
			}
		}
	}
	cfg.ConfigId = configHash(cfg)
	if err := s.snapshots.SaveProxySnapshot(ctx, binding.ID, cfg); err != nil {
		return nil, status.Error(codes.Unavailable, "cannot persist proxy snapshot")
	}
	if grpc.ServerTransportStreamFromContext(ctx) != nil {
		if err := grpc.SetHeader(ctx, metadata.Pairs("omny-proxy-assignment", "1")); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// configHash вычисляет стабильный хеш конфигурации (без config_id).
func configHash(cfg *proxyv1.ProxyConfig) string {
	b, err := json.Marshal(cfg.GetHosts())
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// jsonString сериализует map в JSON-строку (пустая строка для nil/пустого).
func jsonString(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

// uint64Ptr возвращает значение указателя или 0.
func uint64Ptr(p *uint64) uint64 {
	if p == nil {
		return 0
	}
	return *p
}

// SendData читает поток и записывает значения в историю.
func (s *ProxyServer) SendData(stream proxyv1.ProxyService_SendDataServer) error {
	var tlsState *tls.ConnectionState
	if p, ok := peer.FromContext(stream.Context()); ok {
		if id, ok := p.AuthInfo.(credentials.TLSInfo); ok {
			tlsState = &id.State
		}
	}
	allowed, ok := history.AllowedHosts(s.sources, tlsState)
	if !ok {
		return status.Error(codes.PermissionDenied, "unauthorized source")
	}
	if !s.writer.Acquire() {
		return status.Error(codes.Unavailable, "receiver busy")
	}
	defer s.writer.Release()
	ctx, cancel := context.WithTimeout(stream.Context(), history.RequestTimeout)
	defer cancel()
	binding, registered := s.identity(ctx)
	if len(s.bindings) > 0 && !registered {
		return status.Error(codes.PermissionDenied, "unknown proxy identity")
	}
	if registered {
		if err := stream.SendHeader(metadata.Pairs("omny-proxy-assignment", "1")); err != nil {
			return err
		}
	}
	type fragment struct {
		data *proxyv1.ProxyData
		err  error
	}
	fragments := make(chan fragment)
	go func() {
		for {
			d, err := stream.Recv()
			select {
			case fragments <- fragment{d, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	wire := make(map[*model.LogEntry]history.WireLog)
	var fingerprint string
	if tlsState != nil {
		fingerprint = protocol.VerifiedFingerprint(*tlsState)
	}
	var samples []store.Sample
	var loadedVersion string
	var historic map[uint64]historicItem
	var logHosts map[uint64]string
	var batch string
	var size, frames int
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case part := <-fragments:
			if part.err == io.EOF {
				report, err := s.writer.WriteRouted(ctx, batch, samples, wire, fingerprint, true)
				if err != nil {
					return status.Error(codes.InvalidArgument, err.Error())
				}
				ack := &proxyv1.SendDataResponse{BatchId: batch, Success: report.Response == "success", Info: report.Info, Processed: report.Processed, Failed: report.Failed, Total: report.Processed + report.Failed}
				for _, r := range report.Results {
					ack.Results = append(ack.Results, &proxyv1.SampleResult{SampleId: r.SampleID, Status: proxyv1.SampleResult_Status(proxyv1.SampleResult_Status_value[r.Status]), Reason: r.Reason})
				}
				return stream.SendAndClose(ack)
			}
			if part.err != nil {
				return part.err
			}
			d := part.data
			frames++
			size += proto.Size(d)
			if frames > history.MaxSamples || size > history.MaxBytes || len(samples)+len(d.Values)+len(d.Logs) > history.MaxSamples {
				return status.Error(codes.ResourceExhausted, "batch limit exceeded")
			}
			if frames == 1 {
				batch = d.BatchId
			} else if batch != d.BatchId {
				return status.Error(codes.InvalidArgument, "inconsistent batch ID")
			}
			if registered && s.snapshots != nil && d.ConfigId != "" && loadedVersion != d.ConfigId {
				loadedVersion = d.ConfigId
				snapshot, err := s.snapshots.ProxySnapshot(ctx, binding.ID, d.ConfigId)
				historic = nil
				logHosts = nil
				if err == nil && snapshot.GetConfigId() == d.ConfigId {
					historic = historicalItems(snapshot)
					logHosts = make(map[uint64]string)
					for _, h := range snapshot.Hosts {
						if h.GetAcceptsLogs() {
							logHosts[h.Hostid] = h.Name
						}
					}
				}
			}
			if len(d.Logs) > 0 {
				if !registered || s.snapshots == nil || d.ConfigId == "" {
					return status.Error(codes.PermissionDenied, "assigned proxy required for logs")
				}
				name, assigned := logHosts[d.Hostid]
				for _, l := range d.Logs {
					if l == nil {
						return status.Error(codes.InvalidArgument, "missing log")
					}
					sample := history.VMLog(s.cache, d.Host, protocol.LogEntry{Host: d.Host, Source: l.Source, Message: l.Message, Clock: l.Clock, NS: l.Ns, Severity: l.Severity, SampleID: l.SampleId})
					switch {
					case logHosts == nil:
						sample.Reason = "assignment_unavailable"
					case !assigned || name != d.Host || l.SampleId == "" || l.Clock <= 0:
						sample.Reason = "source_mismatch"
					default:
						sample.Reason = ""
						sample.Log.HostID = d.Hostid
						sample.Address.HostID = d.Hostid
						sample.Requested.HostID = d.Hostid
					}
					wire[sample.Log] = history.WireLog{Source: history.LogSource{Host: d.Host, HostID: d.Hostid, Config: d.ConfigId}, Entry: l}
					history.Authorize(&sample, allowed)
					samples = append(samples, sample)
				}
			}
			for _, v := range d.Values {
				if v == nil {
					return status.Error(codes.InvalidArgument, "missing value")
				}
				input := protocol.AgentData{SampleID: v.SampleId, Host: d.Host, Key: v.Key, Clock: v.Clock, NS: v.Ns, Value: v.Value, Source: v.Source, Timestamp: v.Timestamp, LastLogSize: v.Lastlogsize, Mtime: v.Mtime, Severity: int(v.Severity), LogEventID: int(v.Logeventid)}
				sample := history.Metric(s.cache, input, d.Hostid, v.Itemid)
				if !registered && d.ConfigId == "" {
					if item, ok := s.cache.Item(sample.Address.ItemID); ok {
						host, _ := s.cache.Host(item.HostID)
						if item.Collector(host) != 0 {
							return status.Error(codes.PermissionDenied, "assigned item requires registered proxy")
						}
					}
				}
				if registered || d.ConfigId != "" {
					if !registered {
						return status.Error(codes.PermissionDenied, "proxy identity required")
					}
					if s.snapshots == nil || d.ConfigId == "" {
						return status.Error(codes.FailedPrecondition, "proxy snapshot required")
					}
					target, ok := historic[v.Itemid]
					if historic == nil {
						sample.Reason = "assignment_unavailable"
					} else if !ok || target.host.Hostid != d.Hostid || target.host.Name != d.Host || target.item.Key != v.Key || v.SampleId == "" || v.Clock <= 0 {
						sample.Reason = "source_mismatch"
					} else {
						sample.Reason = ""
						sample.Address = sample.Requested
						sample.Value.ItemID = v.Itemid
						sample.Value.ValueType = int(target.item.ValueType)
					}
				}
				history.Authorize(&sample, allowed)
				samples = append(samples, sample)
			}
		}
	}
}

type historicItem struct {
	host *proxyv1.ProxyHost
	item *proxyv1.ProxyItem
}

func historicalItems(cfg *proxyv1.ProxyConfig) map[uint64]historicItem {
	out := make(map[uint64]historicItem)
	for _, h := range cfg.Hosts {
		for _, it := range h.Items {
			out[it.Itemid] = historicItem{h, it}
		}
	}
	return out
}
