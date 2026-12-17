package verify

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
	px "omny.dev/proto/proxy/v1"
)

func must[T any](t *testing.T, v T, e error) T {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func profile(t *testing.T, name, target string) *tls.Config {
	dir := filepath.Join(os.Getenv("STAGE2_CERTS"), name)
	c, e := protocol.ClientTLSConfig(protocol.ModeCert, protocol.PSK{}, &protocol.Cert{CAFile: filepath.Join(dir, "ca.crt"), CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), ServerName: target})
	return must(t, c, e)
}
func client(t *testing.T, addr, who, target string) *grpc.ClientConn {
	c, e := grpc.NewClient(os.Getenv(addr), grpc.WithTransportCredentials(credentials.NewTLS(profile(t, who, target))))
	must(t, c, e)
	t.Cleanup(func() { c.Close() })
	return c
}
func sql(t *testing.T, db *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	_, err := db.Exec(t.Context(), q, args...)
	if err != nil {
		t.Fatal(err)
	}
}
func count(t *testing.T, db *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		if fn() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out")
}
func tcp(t *testing.T, format protocol.Format, host string, rows []protocol.LogEntry, lost bool) protocol.InfoResponse {
	t.Helper()
	c, e := tls.Dial("tcp", os.Getenv("STAGE2_TCP"), profile(t, "agent", "omny-logs"))
	must(t, c, e)
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	batch := "batch"
	if len(rows) > 0 && rows[0].SampleID == "" {
		batch = ""
	}
	data, e := json.Marshal(protocol.LogDataRequest{Request: "log data", Host: host, BatchID: batch, Data: rows})
	must(t, data, e)
	if e := format.Write(c, data); e != nil {
		t.Fatal(e)
	}
	if lost {
		return protocol.InfoResponse{}
	}
	reply, e := format.Read(c, 1<<20)
	must(t, reply, e)
	var a protocol.InfoResponse
	if e = json.Unmarshal(reply, &a); e != nil {
		t.Fatal(e)
	}
	if a.BatchID != batch {
		t.Fatalf("invalid ACK: %+v", a)
	}
	return a
}
func expect(t *testing.T, a protocol.InfoResponse, state string) {
	t.Helper()
	if len(a.Results) != 1 || a.Results[0].Status != state {
		t.Fatalf("expected %s: %+v", state, a)
	}
}
func TestNetworkIngest(t *testing.T) {
	if os.Getenv("STAGE2_CERTS") == "" {
		t.Skip("started by make -C OmnyDeploy verify-logs-ingest")
	}
	ctx := t.Context()
	server, e := pgxpool.New(ctx, os.Getenv("STAGE2_SERVER_DSN"))
	must(t, server, e)
	defer server.Close()
	db, e := pgxpool.New(ctx, os.Getenv("STAGE2_LOGS_DSN"))
	must(t, db, e)
	defer db.Close()
	host := "stage1-main"
	hostid, e := strconv.ParseUint(os.Getenv("STAGE2_HOST"), 10, 64)
	must(t, hostid, e)
	proxyConn := client(t, "STAGE2_RPC", "proxy", "omny-logs")
	logs := pb.NewLogsServiceClient(proxyConn)
	proxyControl := px.NewProxyServiceClient(client(t, "STAGE2_SERVER_RPC", "proxy", "omny-server"))
	conf, e := proxyControl.GetConfig(ctx, &px.ProxyConfigRequest{Name: "stage2-proxy", SupportsLogs: true})
	must(t, conf, e)
	now := time.Now().Unix()
	row := func(id string) protocol.LogEntry {
		return protocol.LogEntry{SampleID: id, Source: "test", Message: id, Severity: "INFO", Clock: now}
	}
	send := func(hostname, snapshot string, r protocol.LogEntry) (*px.SendDataResponse, error) {
		return logs.WriteProxy(ctx, &px.ProxyData{Host: hostname, Hostid: hostid, ConfigId: snapshot, BatchId: "pb-batch", Logs: []*px.ProxyLog{{SampleId: r.SampleID, Source: r.Source, Message: r.Message, Clock: r.Clock, Severity: r.Severity, Ns: r.NS}}})
	}
	checkProxy := func(r protocol.LogEntry, want px.SampleResult_Status) {
		a, e := send(host, conf.ConfigId, r)
		must(t, a, e)
		if a.BatchId != "pb-batch" || len(a.Results) != 1 || a.Results[0].Status != want {
			t.Fatalf("proxy ack %v", a)
		}
	}
	one := row("lost-ack")
	tcp(t, protocol.Line, host, []protocol.LogEntry{one}, true)
	eventually(t, func() bool {
		return count(t, db, "SELECT count(*) FROM log_receipts WHERE sample_id=$1", one.SampleID) == 1
	})
	checkProxy(one, px.SampleResult_stored)
	concurrent := row("concurrent")
	type rpcResult struct {
		ack *px.SendDataResponse
		err error
	}
	simultaneous := make(chan rpcResult, 1)
	go func() { a, err := send(host, conf.ConfigId, concurrent); simultaneous <- rpcResult{a, err} }()
	expect(t, tcp(t, protocol.ZBXD, host, []protocol.LogEntry{concurrent}, false), "stored")
	rpc := <-simultaneous
	must(t, rpc.ack, rpc.err)
	if rpc.ack.Results[0].Status != px.SampleResult_stored || count(t, db, "SELECT count(*) FROM vm_logs WHERE sample_id='concurrent'") != 1 {
		t.Fatal("concurrent route replay", rpc.ack)
	}
	one.Message = "conflict"
	checkProxy(one, px.SampleResult_rejected)
	if count(t, db, "SELECT count(*) FROM vm_logs WHERE sample_id='lost-ack'") != 1 {
		t.Fatal("duplicate")
	}
	a, e := send(host, "missing", row("unavailable"))
	must(t, a, e)
	if a.Results[0].Status != px.SampleResult_retry {
		t.Fatal(a)
	}
	a, e = send("stage1-other", conf.ConfigId, row("wrong-host"))
	must(t, a, e)
	if a.Results[0].Status != px.SampleResult_rejected {
		t.Fatal(a)
	}
	_, e = logs.Forward(ctx, &pb.ForwardRequest{})
	if status.Code(e) != codes.PermissionDenied {
		t.Fatal("untrusted delegate", e)
	}
	_, e = pb.NewLogsControlClient(client(t, "STAGE2_SERVER_RPC", "proxy", "omny-server")).ClaimLogIDs(ctx, &pb.IDs{Ids: []string{"spoof"}})
	if status.Code(e) != codes.Unauthenticated {
		t.Fatal("control ACL", e)
	}
	adapter := pb.NewLogsServiceClient(client(t, "STAGE2_RPC", "omny-server", "omny-logs"))
	leaf := profile(t, "agent", "omny-logs").Certificates[0].Certificate[0]
	f := sha256.Sum256(leaf)
	forwarded, e := adapter.Forward(ctx, &pb.ForwardRequest{Fingerprint: hex.EncodeToString(f[:]), Batch: &px.ProxyData{Host: host, BatchId: "delegate", Logs: []*px.ProxyLog{{SampleId: "forwarded", Message: "forwarded", Clock: now}}}})
	must(t, forwarded, e)
	if forwarded.Processed != 1 || forwarded.Results[0].Status != px.SampleResult_stored {
		t.Fatal("trusted adapter", forwarded)
	}
	_, e = adapter.Forward(ctx, &pb.ForwardRequest{Batch: &px.ProxyData{Host: host, BatchId: "invalid", Logs: []*px.ProxyLog{{SampleId: "would-be-valid"}, {SampleId: " "}}}})
	if status.Code(e) != codes.InvalidArgument || count(t, server, "SELECT count(*) FROM sample_owners WHERE sample_id='would-be-valid'") != 0 {
		t.Fatal("invalid batch persisted", e)
	}

	// Force failure after global claim, before local commit. The whole receipt/data transaction rolls back.
	sql(t, db, "ALTER TABLE vm_logs ADD CONSTRAINT stage2_fail CHECK (message <> 'fault')")
	expect(t, tcp(t, protocol.ZBXD, host, []protocol.LogEntry{row("fault")}, false), "retry")
	if count(t, db, "SELECT count(*) FROM log_receipts WHERE sample_id='fault'") != 0 || count(t, server, "SELECT count(*) FROM sample_owners WHERE sample_id='fault'") != 1 {
		t.Fatal("partial commit")
	}
	sql(t, db, "ALTER TABLE vm_logs DROP CONSTRAINT stage2_fail")
	checkProxy(row("fault"), px.SampleResult_stored)
	// The metric transaction and the log control RPC compete for the same key.
	var item *px.ProxyItem
	for _, h := range conf.Hosts {
		if h.Hostid == hostid {
			for _, v := range h.Items {
				if v.Key == "stage1-metric" {
					item = v
				}
			}
		}
	}
	if item == nil {
		t.Fatal("missing assigned metric")
	}
	sendMetric := func(id string) (*px.SendDataResponse, error) {
		stream, err := proxyControl.SendData(ctx)
		if err != nil {
			return nil, err
		}
		err = stream.Send(&px.ProxyData{Host: host, Hostid: hostid, ConfigId: conf.ConfigId, BatchId: "metric-batch", Values: []*px.ProxyValue{{SampleId: id, Itemid: item.Itemid, Key: item.Key, Value: "1", Clock: now}}})
		if err != nil {
			return nil, err
		}
		return stream.CloseAndRecv()
	}
	metric, e := sendMetric("lost-ack")
	must(t, metric, e)
	if len(metric.Results) != 1 || metric.Results[0].Reason != "sample_id_conflict" {
		t.Fatal("metric accepted reserved log ID", metric)
	}
	metric, e = sendMetric("metric-owned")
	must(t, metric, e)
	if metric.Results[0].Status != px.SampleResult_stored {
		t.Fatal(metric)
	}
	checkProxy(row("metric-owned"), px.SampleResult_rejected)
	type outcome struct {
		ack *px.SendDataResponse
		err error
	}
	ch := make(chan outcome, 1)
	go func() { a, e := sendMetric("race"); ch <- outcome{a, e} }()
	res := tcp(t, protocol.Line, host, []protocol.LogEntry{row("race")}, false)
	m := <-ch
	must(t, m.ack, m.err)
	if m.ack == nil || len(m.ack.Results) != 1 || m.ack.Results[0] == nil || len(res.Results) != 1 {
		t.Fatalf("incomplete ACKs: metric=%+v log=%+v", m.ack, res)
	}
	t.Logf("race metric=%s log=%s", m.ack.Results[0].Status, res.Results[0].Status)
	if m.ack.Results[0].Status == px.SampleResult_stored {
		expect(t, res, "rejected")
	} else if m.ack.Results[0].Reason == "sample_id_conflict" {
		expect(t, res, "stored")
	} else {
		t.Fatal(m.ack)
	}
	if count(t, db, "SELECT count(*) FROM log_receipts WHERE sample_id='race'")+count(t, server, "SELECT count(*) FROM ingest_receipts WHERE sample_id='race'") != 1 {
		t.Fatal("kind ownership race")
	}

	// Populate both transports for the existing real-browser acceptance scenario.
	for i := 1; i <= 42; i++ {
		r := row(fmt.Sprintf("browser-%02d", i))
		r.Message = fmt.Sprintf("event-%d", i)
		r.Source = "syslog"
		if i%2 == 0 {
			checkProxy(r, px.SampleResult_stored)
		} else {
			expect(t, tcp(t, protocol.Line, host, []protocol.LogEntry{r}, false), "stored")
		}
	}
	r := row("auth-only")
	r.Source = "auth"
	checkProxy(r, px.SampleResult_stored)
	r = row("other-host-only")
	r.Source = "auth"
	expect(t, tcp(t, protocol.Line, "stage1-other", []protocol.LogEntry{r}, false), "stored")
	legacy := row("")
	legacy.Source = "legacy"
	if ack := tcp(t, protocol.Line, host, []protocol.LogEntry{legacy}, false); ack.Response != "success" || len(ack.Results) != 0 {
		t.Fatal(ack)
	}
	// Queue a log older than retention; the launcher restarts two workers before testing its retry.
	r = row("expired")
	r.Clock = 1
	checkProxy(r, px.SampleResult_stored)
}
func TestAfterRestart(t *testing.T) {
	if os.Getenv("STAGE2_CERTS") == "" {
		t.Skip("requires stage-2 stand")
	}
	db, e := pgxpool.New(t.Context(), os.Getenv("STAGE2_LOGS_DSN"))
	must(t, db, e)
	defer db.Close()
	server, e := pgxpool.New(t.Context(), os.Getenv("STAGE2_SERVER_DSN"))
	must(t, server, e)
	defer server.Close()
	eventually(t, func() bool { return count(t, db, "SELECT count(*) FROM vm_logs WHERE sample_id='expired'") == 0 })
	r := protocol.LogEntry{SampleID: "expired", Source: "test", Message: "expired", Clock: 1, Severity: "INFO"}
	expect(t, tcp(t, protocol.Line, "stage1-main", []protocol.LogEntry{r}, false), "stored")
	if count(t, db, "SELECT count(*) FROM vm_logs WHERE sample_id='expired'") != 0 {
		t.Fatal("resurrection")
	}
	hostid := count(t, server, "SELECT hostid FROM hosts WHERE name='stage1-other'")
	// Stall ClaimLogIDs after Resolve has authorised this host; commit deletion and
	// wait for its tombstone before allowing the old resolution to reach the writer.
	tx, err := server.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(t.Context(), "LOCK TABLE sample_owners IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	late := make(chan protocol.InfoResponse, 1)
	go func() {
		late <- tcp(t, protocol.Line, "stage1-other", []protocol.LogEntry{{SampleID: "race-delete", Message: "late"}}, false)
	}()
	eventually(t, func() bool {
		return count(t, server, "SELECT count(*) FROM pg_locks WHERE relation='sample_owners'::regclass AND NOT granted") > 0
	})
	sql(t, server, "DELETE FROM hosts WHERE hostid=$1", hostid)
	req, e := http.NewRequestWithContext(context.Background(), "GET", os.Getenv("STAGE2_HTTP")+fmt.Sprintf("/api/v1/logs?hostid=%d", hostid), nil)
	must(t, req, e)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("STAGE2_TOKEN"))
	resp, e := http.DefaultClient.Do(req)
	must(t, resp, e)
	defer resp.Body.Close()
	var page struct {
		Total  int
		Result []any
	}
	if e = json.NewDecoder(resp.Body).Decode(&page); e != nil || resp.StatusCode != 200 || page.Total != 0 || len(page.Result) != 0 {
		t.Fatal("deleted host visible", e)
	}
	eventually(t, func() bool {
		return count(t, db, "SELECT count(*) FROM log_hosts WHERE hostid=$1 AND deleted", hostid) == 1
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case answer := <-late:
		expect(t, answer, "rejected")
	case <-time.After(16 * time.Second):
		t.Fatal("missing race ACK")
	}
	if count(t, db, "SELECT count(*) FROM vm_logs WHERE sample_id='race-delete'") != 0 {
		t.Fatal("stale resolve revived deleted host")
	}
	sql(t, server, "INSERT INTO hosts(name) VALUES('stage1-other')")
	newID := count(t, server, "SELECT hostid FROM hosts WHERE name='stage1-other'")
	if newID == hostid || count(t, db, "SELECT count(*) FROM vm_logs WHERE hostid=$1", newID) != 0 {
		t.Fatal("recreated host inherited logs")
	}
}

func TestControlOutage(t *testing.T) {
	if os.Getenv("STAGE2_CERTS") == "" {
		t.Skip("requires stage-2 stand")
	}
	expect(t, tcp(t, protocol.Line, "stage1-main", []protocol.LogEntry{{SampleID: "offline", Message: "offline", Clock: 1}}, false), "retry")
	db, e := pgxpool.New(t.Context(), os.Getenv("STAGE2_LOGS_DSN"))
	must(t, db, e)
	defer db.Close()
	if count(t, db, "SELECT count(*) FROM log_receipts WHERE sample_id='offline'") != 0 {
		t.Fatal("unconfirmed receipt")
	}
}

// TestNetworkIngest dropped the TCP response. Reconstruct the exact payload
// from the independent database connection after both receivers restarted.
func TestCommitBeforeLostACK(t *testing.T) {
	if os.Getenv("STAGE2_CERTS") == "" {
		t.Skip("verify-logs-ownership")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, os.Getenv("STAGE2_LOGS_DSN"))
	must(t, db, err)
	defer db.Close()
	id := "lost-ack"
	var clock int64
	if err := db.QueryRow(ctx, "SELECT clock FROM vm_logs WHERE sample_id=$1", id).Scan(&clock); err != nil {
		t.Fatal(err)
	}
	hostid, err := strconv.ParseUint(os.Getenv("STAGE2_HOST"), 10, 64)
	must(t, hostid, err)
	control := px.NewProxyServiceClient(client(t, "STAGE2_SERVER_RPC", "proxy", "omny-server"))
	conf, err := control.GetConfig(ctx, &px.ProxyConfigRequest{Name: "stage2-proxy", SupportsLogs: true})
	must(t, conf, err)
	logs := pb.NewLogsServiceClient(client(t, "STAGE2_RPC", "proxy", "omny-logs"))
	a, err := logs.WriteProxy(ctx, &px.ProxyData{Host: "stage1-main", Hostid: hostid, ConfigId: conf.ConfigId, BatchId: "after-restart", Logs: []*px.ProxyLog{{SampleId: id, Source: "test", Message: id, Clock: clock, Severity: "INFO"}}})
	must(t, a, err)
	if len(a.Results) != 1 || a.Results[0].Status != px.SampleResult_stored {
		t.Fatal(a)
	}
	for _, table := range []string{"log_receipts", "vm_logs"} {
		if count(t, db, "SELECT count(*) FROM "+table+" WHERE sample_id=$1", id) != 1 {
			t.Fatal(table)
		}
	}
}
