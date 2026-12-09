package history

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
	proxy "omny.dev/proto/proxy/v1"
	"omny.dev/proto/proxyack"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// The separate pool allows control callbacks and metric commits to use the main
// pool even when all forwarders are waiting for an acknowledgement.
type LogRoute struct {
	Pool   *pgxpool.Pool
	Client pb.LogsServiceClient
}

func (r *LogRoute) Mode(ctx context.Context) (string, error) {
	var mode string
	err := r.Pool.QueryRow(ctx, "SELECT mode FROM logs_route WHERE singleton").Scan(&mode)
	return mode, err
}

type LogSource struct {
	Host, Config string
	HostID       uint64
}
type WireLog struct {
	Source LogSource
	Entry  *proxy.ProxyLog
}

// Log entries are keyed by their local Log pointer, which survives prepare's
// deduplication, including for anonymous legacy records.
func (w *Writer) WriteRouted(ctx context.Context, batch string, samples []store.Sample, wire map[*model.LogEntry]WireLog, fingerprint string, proxied bool) (Report, error) {
	if w.route == nil || len(wire) == 0 {
		return w.Write(ctx, batch, samples)
	}
	unique, err := prepare(batch, samples)
	if err != nil {
		return Report{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	gateCtx, endGate := context.WithTimeout(ctx, 2*time.Second)
	mode, err := w.route.Mode(gateCtx)
	endGate()
	if err == nil && mode == "local" {
		return w.Write(ctx, batch, unique)
	}
	results := make([]protocol.SampleResult, len(unique))
	groups := make(map[LogSource][]int)
	var metrics []store.Sample
	var metricIndex []int
	for i, s := range unique {
		if s.Log == nil {
			metrics = append(metrics, s)
			metricIndex = append(metricIndex, i)
			continue
		}
		result := protocol.SampleResult{SampleID: s.ID, Status: "retry", Reason: "logs_unavailable"}
		switch s.Reason {
		case "source_mismatch", "sample_id_conflict":
			result.Status = "rejected"
			result.Reason = s.Reason
		case "assignment_unavailable":
			result.Reason = s.Reason
		default:
			if mode == "forward" && w.route.Client != nil {
				key := wire[s.Log].Source
				groups[key] = append(groups[key], i)
			}
		}
		results[i] = result
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.route.forwardGroups(ctx, batch, groups, wire, unique, results, fingerprint, proxied)
	}()
	ack := protocol.InfoResponse{Response: "success", BatchID: batch}
	var stored int64
	if len(metrics) > 0 {
		metricCtx, endMetrics := context.WithTimeout(ctx, 4*time.Second)
		report, err := w.Write(metricCtx, batch, metrics)
		endMetrics()
		if err != nil {
			<-done
			return Report{}, err
		}
		if batch == "" {
			stored = report.Processed
			ack.Response = report.Response
		} else {
			for j, i := range metricIndex {
				results[i] = report.Results[j]
			}
		}
	}
	<-done
	for _, r := range results {
		if r.Status == "stored" {
			stored++
		}
		if batch == "" && r.Status == "retry" {
			ack.Response = "failed"
		}
	}
	if batch != "" {
		ack.Results = results
	}
	failed := int64(len(results)) - stored
	ack.Info = fmt.Sprintf("processed: %d; failed: %d; total: %d", stored, failed, len(results))
	return Report{ack, stored, failed}, nil
}

func (route *LogRoute) forwardGroups(ctx context.Context, batch string, groups map[LogSource][]int, wire map[*model.LogEntry]WireLog, samples []store.Sample, results []protocol.SampleResult, fingerprint string, proxied bool) {
	if len(groups) == 0 {
		return
	}
	forwardCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tx, err := route.Pool.Begin(forwardCtx)
	if err != nil {
		return
	}
	defer tx.Rollback(context.Background())
	var active string
	if err := tx.QueryRow(forwardCtx, "SELECT mode FROM logs_route WHERE singleton FOR SHARE").Scan(&active); err != nil || active != "forward" {
		return
	}
	for source, positions := range groups {
		if forwardCtx.Err() != nil {
			return
		}
		b := &proxy.ProxyData{BatchId: batch, Host: source.Host, Hostid: source.HostID, ConfigId: source.Config}
		for _, i := range positions {
			b.Logs = append(b.Logs, wire[samples[i].Log].Entry)
		}
		ack, err := route.Client.Forward(forwardCtx, &pb.ForwardRequest{Batch: b, Fingerprint: fingerprint, Proxied: proxied})
		if err != nil {
			continue
		}
		verified, ok := forwardResults(b, ack)
		if ok {
			for j, i := range positions {
				results[i] = verified[j]
			}
		}
	}
}

func forwardResults(b *proxy.ProxyData, ack *proxy.SendDataResponse) ([]protocol.SampleResult, bool) {
	n := len(b.Logs)
	if ack == nil || ack.BatchId != b.BatchId || ack.Total != int64(n) || ack.Processed < 0 || ack.Processed > ack.Total || ack.Failed != ack.Total-ack.Processed {
		return nil, false
	}
	out := make([]protocol.SampleResult, n)
	if b.BatchId == "" {
		if len(ack.Results) != 0 || !ack.Success && ack.Failed == 0 {
			return nil, false
		}
		for i := range out {
			out[i].Status = "rejected"
			if !ack.Success {
				out[i].Status = "retry"
			}
			if int64(i) < ack.Processed {
				out[i].Status = "stored"
			}
		}
		return out, true
	}
	if !ack.Success {
		return nil, false
	}
	ids := make([]string, n)
	for i, l := range b.Logs {
		ids[i] = l.SampleId
	}
	m, err := proxyack.Validate(b.BatchId, ids, ack)
	if err != nil || len(m) != n {
		return nil, false
	}
	var stored int64
	for i, id := range ids {
		r := m[id]
		if r.Status == proxy.SampleResult_unspecified {
			return nil, false
		}
		out[i] = protocol.SampleResult{SampleID: id, Status: r.Status.String(), Reason: r.Reason}
		if r.Status == proxy.SampleResult_stored {
			stored++
		}
	}
	return out, stored == ack.Processed
}
