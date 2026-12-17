package ingest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

type claimControl struct {
	pb.LogsControlClient
	calls      []string
	fail       bool
	hang, lose bool
	after      func()
}

func (c *claimControl) ClaimLogIDs(ctx context.Context, in *pb.IDs, opts ...grpc.CallOption) (*pb.IDs, error) {
	c.calls = append(c.calls, in.Ids...)
	if c.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if c.fail {
		return nil, status.Error(codes.Unavailable, "claim unavailable")
	}
	resp, err := c.LogsControlClient.ClaimLogIDs(ctx, in, opts...)
	if c.after != nil {
		c.after()
	}
	if c.lose && err == nil {
		return nil, status.Error(codes.Unavailable, "lost response")
	}
	return resp, err
}
func ownershipFixture(t *testing.T) (*Service, *claimControl, *pb.Source, *pgxpool.Pool) {
	t.Helper()
	root := os.Getenv("STAGE2_CERTS")
	if root == "" {
		t.Skip("verify-logs-ownership")
	}
	db := func(key string) *pgxpool.Pool {
		p, e := pgxpool.New(t.Context(), os.Getenv(key))
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(p.Close)
		return p
	}
	profile := func(who string) *protocol.Cert {
		dir := filepath.Join(root, who)
		return &protocol.Cert{CAFile: filepath.Join(dir, "ca.crt"), CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), ServerName: "omny-server"}
	}
	cfg, e := protocol.ClientTLSConfig(protocol.ModeCert, protocol.PSK{}, profile("omny-logs"))
	if e != nil {
		t.Fatal(e)
	}
	conn, e := grpc.NewClient(os.Getenv("STAGE2_SERVER_RPC"), grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { conn.Close() })
	c := &claimControl{LogsControlClient: pb.NewLogsControlClient(conn)}
	agent, e := protocol.ClientTLSConfig(protocol.ModeCert, protocol.PSK{}, profile("agent"))
	if e != nil {
		t.Fatal(e)
	}
	src := &pb.Source{Name: "stage1-main", Fingerprint: fmt.Sprintf("%x", sha256.Sum256(agent.Certificates[0].Certificate[0]))}
	return &Service{DB: db("STAGE2_LOGS_DSN"), Control: c}, c, src, db("STAGE2_SERVER_DSN")
}
func logRow(id string) protocol.LogEntry {
	return protocol.LogEntry{SampleID: id, Source: "test", Clock: time.Now().Unix(), NS: 9, Severity: "INFO", Message: "fixed"}
}
func writeRows(t *testing.T, s *Service, src *pb.Source, entries ...protocol.LogEntry) report {
	t.Helper()
	r, e := s.write(t.Context(), src, "batch", entries)
	if e != nil {
		t.Fatal(e)
	}
	t.Log(r.Results)
	return r
}
func TestClaimOnlyOutage(t *testing.T) {
	s, c, src, _ := ownershipFixture(t)
	a, b := logRow("L0"), logRow("L1")
	short, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	first, err := s.write(short, src, "batch", []protocol.LogEntry{a})
	if err != nil || first.processed != 1 || strings.Join(c.calls, ",") != "L0" {
		t.Fatal("short proxy deadline", first, err, c.calls)
	}
	c.fail = true
	c.calls = nil
	r := writeRows(t, s, src, a, b)
	if r.Results[0].Status != "stored" || r.Results[1].Status != "retry" || r.Results[1].Reason != "control_unavailable" || strings.Join(c.calls, ",") != "L1" {
		t.Fatal(r, c.calls)
	}
	for i, id := range []string{"L0", "L1"} {
		for _, table := range []string{"log_receipts", "vm_logs"} {
			var n int
			if err := s.DB.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE sample_id=$1", id).Scan(&n); err != nil || n != 1-i {
				t.Fatal(table, n, err)
			}
		}
	}
	c.hang = true
	shortRetry, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	retry, err := s.write(shortRetry, src, "batch", []protocol.LogEntry{logRow("short-hang")})
	if err != nil || retry.Results[0].Status != "retry" {
		t.Fatal(retry, err)
	}
	var queued bool
	if err := s.DB.QueryRow(t.Context(), "SELECT EXISTS(SELECT FROM log_claims WHERE sample_id=$1)", "short-hang").Scan(&queued); err != nil || !queued {
		t.Fatal("short deadline lost job", err)
	}
	c.hang = false
	changed := a
	changed.Message += "!"
	if writeRows(t, s, src, changed).Results[0].Reason != "sample_id_conflict" {
		t.Fatal("changed payload")
	}
	src.Name = "stage1-other"
	if writeRows(t, s, src, a).Results[0].Reason != "sample_id_conflict" {
		t.Fatal("changed host")
	}
	src.Name = "denied"
	if writeRows(t, s, src, a).Results[0].Reason != "source_mismatch" {
		t.Fatal("source ACL")
	}
}

var errHistoricalID = errors.New("historical extended log ID")

// This is the only issuer. Run once on a disposable pair before any ol1
// issuance. Locks cover both snapshots. Stream receipt IDs in bounded pages.
func auditPair(ctx context.Context, server, logs *pgxpool.Pool) (*proof, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	a, err := server.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer a.Rollback(context.Background())
	b, err := logs.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Rollback(context.Background())
	if _, err = a.Exec(ctx, "LOCK TABLE logs_route,sample_owners,ingest_receipts,ingest_jobs,history,history_uint,history_str,history_text,history_log IN SHARE MODE"); err != nil {
		return nil, err
	}
	if _, err = b.Exec(ctx, "LOCK TABLE logs_transfer_gate,logs_transfer_runs,logs_access,log_receipts,vm_logs IN SHARE MODE"); err != nil {
		return nil, err
	}
	var p proof
	if err = b.QueryRow(ctx, "SELECT origin,epoch,transfer_epoch FROM log_claim_scope").Scan(&p.Scope.Origin, &p.Scope.Authority, &p.Scope.Transfer); err != nil {
		return nil, err
	}
	if err = a.QueryRow(ctx, `SELECT replace(installation_id::text,'-',''),replace(ownership_generation::text,'-','')
 FROM logs_route WHERE installation_id::text=$1 AND
 EXISTS(SELECT FROM schema_migrations WHERE version='00037_log_id_ownership') AND
 EXISTS(SELECT FROM pg_constraint WHERE conrelid='sample_owners'::regclass AND conname='owner_legacy_id') AND
 EXISTS(SELECT FROM pg_constraint WHERE conrelid='ingest_receipts'::regclass AND conname='receipt_legacy_id') AND
 EXISTS(SELECT FROM pg_trigger WHERE tgrelid='sample_owners'::regclass AND tgname='owner_permanent' AND tgenabled IN ('O','A'))`, p.Scope.Origin).Scan(&p.Namespace.Installation, &p.Namespace.Generation); err != nil {
		return nil, fmt.Errorf("unverified fence: %w", err)
	}
	var bad bool
	if err = a.QueryRow(ctx, "SELECT EXISTS(SELECT FROM sample_owners WHERE octet_length(sample_id) NOT BETWEEN 1 AND 128)").Scan(&bad); err != nil || bad {
		return nil, fmt.Errorf("owner collision: %v", err)
	}
	for _, table := range []string{"ingest_receipts", "ingest_jobs", "history", "history_uint", "history_str", "history_text", "history_log"} {
		if err = a.QueryRow(ctx, "SELECT EXISTS(SELECT FROM "+table+" LEFT JOIN sample_owners USING(sample_id) WHERE sample_id IS NOT NULL AND kind IS DISTINCT FROM 'metric')").Scan(&bad); err != nil || bad {
			return nil, fmt.Errorf("inconsistent %s: %v", table, err)
		}
	}
	if err = b.QueryRow(ctx, "SELECT EXISTS(SELECT FROM vm_logs v WHERE sample_id IS NOT NULL AND NOT EXISTS(SELECT FROM log_receipts r WHERE r.sample_id=v.sample_id))").Scan(&bad); err != nil || bad {
		return nil, fmt.Errorf("orphan log: %v", err)
	}
	rs, err := b.Query(ctx, "SELECT sample_id FROM log_receipts")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	check := func(ids []string) error {
		var n int
		if err := a.QueryRow(ctx, "SELECT count(*) FROM sample_owners WHERE kind='vm_log' AND sample_id=ANY($1)", ids).Scan(&n); err != nil || n != len(ids) {
			return fmt.Errorf("log owner mismatch: %v", err)
		}
		return nil
	}
	var ids []string
	for rs.Next() {
		var id string
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		if len(id) > 128 {
			return nil, errHistoricalID
		}
		ids = append(ids, id)
		if len(ids) == 1000 {
			if err := check(ids); err != nil {
				return nil, err
			}
			ids = ids[:0]
		}
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	if err := check(ids); err != nil {
		return nil, err
	}
	return &p, nil
}

func TestMixedOwnershipBatch(t *testing.T) {
	s, c, src, server := ownershipFixture(t)
	a, b := logRow("mix-a"), logRow("mix-b")
	if writeRows(t, s, src, a).processed != 1 {
		t.Fatal("initial")
	}
	p, err := auditPair(t.Context(), server, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	n := logRow("ol1:" + p.Namespace.Installation + ":" + p.Namespace.Generation + ":" + strings.Repeat("b", 64))
	c.calls = nil
	if writeRows(t, s, src, n).Results[0].Status != "retry" || len(c.calls) != 0 {
		t.Fatal("missing proof")
	}
	foreign := *p
	foreign.Namespace.Installation = "another"
	if decide(n.SampleID, &foreign, nil) != conflict {
		t.Fatal("foreign installation")
	}
	foreign = *p
	foreign.Namespace.Generation = "another"
	if decide(n.SampleID, &foreign, nil) != conflict {
		t.Fatal("foreign generation")
	}
	s.ownership = p
	t.Run("TestConcurrentOwnership", func(t *testing.T) {
		concurrentOwnership(t, s, src, logRow(n.SampleID[:len(n.SampleID)-1]+"c"))
	})
	if len(c.calls) != 0 {
		t.Fatal("exclusive claim", c.calls)
	}
	c.hang = true
	r := writeRows(t, s, src, a, b, n)
	if r.processed != 2 || r.failed != 1 || r.Results[0].Status != "stored" || r.Results[1].Status != "retry" || r.Results[2].Status != "stored" || strings.Join(c.calls, ",") != "mix-b" {
		t.Fatal(r, c.calls)
	}
	for _, table := range []string{"sample_owners", "ingest_receipts", "ingest_jobs", "history", "history_str", "history_uint", "history_log", "history_text"} {
		var count int
		if err := server.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE sample_id=$1", n.SampleID).Scan(&count); err != nil || count != 0 {
			t.Fatal(table, count, err)
		}
	}
	// An installation with existing extended receipts cannot be treated
	// as a clean, pre-issuance installation on a later audit.
	if _, err := auditPair(t.Context(), server, s.DB); !errors.Is(err, errHistoricalID) {
		t.Fatal("expected historical collision", err)
	}
	s.ownership = nil
	c.calls = nil
	if writeRows(t, s, src, n).processed != 1 || len(c.calls) != 0 {
		t.Fatal("lost ACK")
	}
	for _, table := range []string{"log_receipts", "vm_logs"} {
		var count int
		if err := s.DB.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE sample_id=$1", n.SampleID).Scan(&count); err != nil || count != 1 {
			t.Fatal(table, count, err)
		}
	}
}

func TestLegacyResolutionRecovery(t *testing.T) {
	s, c, src, server := ownershipFixture(t)
	ctx := t.Context()
	a, b := logRow("background"), logRow("metric-first")
	c.fail = true
	if writeRows(t, s, src, a, b).failed != 2 {
		t.Fatal("premature ack")
	}
	if _, err := server.Exec(ctx, "INSERT INTO sample_owners VALUES ($1,'metric')", b.SampleID); err != nil {
		t.Fatal(err)
	}
	s2, c2, _, _ := ownershipFixture(t)
	// Exercise the actual restricted role for background acquisition and commit.
	cfg := s2.DB.Config()
	cfg.ConnConfig.RuntimeParams["role"] = "logs_writer"
	writer, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	s2.DB = writer
	c2.lose = true
	if err := s2.resolveClaims(ctx); status.Code(err) != codes.Unavailable {
		t.Fatal("expected lost response", err)
	}
	if _, err := s.DB.Exec(ctx, "UPDATE log_claims SET due=now()"); err != nil {
		t.Fatal(err)
	}
	c.fail = false
	c2.lose = false
	c.calls = nil
	c2.calls = nil
	done := make(chan error, 2)
	for _, replica := range []*Service{s, s2} {
		go func() { done <- replica.resolveClaims(ctx) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{a.SampleID, b.SampleID} {
		n := 0
		for _, v := range append(c.calls, c2.calls...) {
			if v == id {
				n++
			}
		}
		if n != 1 {
			t.Fatal(id, n)
		}
	}
	s.DB = writer
	c.calls = nil
	c.fail = true
	src.Name = "denied"
	if writeRows(t, s, src, a).Results[0].Reason != "source_mismatch" {
		t.Fatal("source")
	}
	src.Name = "stage1-main"
	r := writeRows(t, s, src, a, b)
	if r.Results[0].Status != "stored" || r.Results[1].Reason != "sample_id_conflict" || len(c.calls) != 0 {
		t.Fatal(r, c.calls)
	}
}

type claimReply struct {
	pb.LogsControlClient
	response *pb.IDs
}

func (c claimReply) ClaimLogIDs(context.Context, *pb.IDs, ...grpc.CallOption) (*pb.IDs, error) {
	return c.response, nil
}
func TestClaimValidation(t *testing.T) {
	for _, tc := range []struct {
		response        *pb.IDs
		valid, conflict bool
	}{
		{nil, false, false}, {&pb.IDs{}, true, false}, {&pb.IDs{Ids: []string{"x"}}, true, true},
		{&pb.IDs{Ids: []string{"x", "x"}}, false, false}, {&pb.IDs{Ids: []string{"y"}}, false, false},
	} {
		s := Service{Control: claimReply{response: tc.response}}
		got, err := s.claim(t.Context(), []string{"x"})
		if (err == nil) != tc.valid || (got["x"] == metricOwner) != tc.conflict {
			t.Fatal(got, err)
		}
	}
}
func TestStaleResolution(t *testing.T) {
	s, c, src, _ := ownershipFixture(t)
	ctx := t.Context()
	s.deferClaims = true
	a := logRow("stale")
	if writeRows(t, s, src, a).Results[0].Status != "retry" || len(c.calls) > 0 {
		t.Fatal("synchronous claim")
	}
	c.after = func() {
		if _, err := s.DB.Exec(ctx, "UPDATE logs_transfer_gate SET paused=true; UPDATE logs_transfer_gate SET paused=false"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.resolveClaims(ctx); err != nil {
		t.Fatal(err)
	}
	var unresolved bool
	if err := s.DB.QueryRow(ctx, "SELECT conflict IS NULL FROM log_claims WHERE sample_id=$1", a.SampleID).Scan(&unresolved); err != nil || !unresolved {
		t.Fatal(unresolved, err)
	}
	if writeRows(t, s, src, a).Results[0].Status != "retry" {
		t.Fatal("stale lease trusted")
	}
	c.after = nil
	if _, err := s.DB.Exec(ctx, observeGate); err != nil {
		t.Fatal(err)
	}
	if writeRows(t, s, src, a).Results[0].Status != "retry" {
		t.Fatal("old decision reused")
	}
	if err := s.resolveClaims(ctx); err != nil {
		t.Fatal(err)
	}
	if writeRows(t, s, src, a).processed != 1 {
		t.Fatal("replay after transfer")
	}
}

// Hold the log transaction past the receipt insert and send the same ID to
// the real metric endpoint. Neither the receipt nor an ACK may escape early.
func concurrentOwnership(t *testing.T, s *Service, src *pb.Source, row protocol.LogEntry) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	dir := filepath.Join(os.Getenv("STAGE2_CERTS"), "proxy")
	tls, err := protocol.ClientTLSConfig(protocol.ModeCert, protocol.PSK{}, &protocol.Cert{
		CAFile: filepath.Join(dir, "ca.crt"), CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), ServerName: "omny-server"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(os.Getenv("STAGE2_SERVER_RPC"), grpc.WithTransportCredentials(credentials.NewTLS(tls)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	proxy := px.NewProxyServiceClient(conn)
	config, err := proxy.GetConfig(ctx, &px.ProxyConfigRequest{Name: "stage2-proxy", SupportsLogs: true})
	if err != nil {
		t.Fatal(err)
	}
	data := &px.ProxyData{Host: src.Name, ConfigId: config.ConfigId, BatchId: "cross-type"}
	for _, host := range config.Hosts {
		for _, item := range host.Items {
			if item.Key == "stage1-metric" {
				data.Hostid = host.Hostid
				for _, id := range []string{row.SampleID, "metric-neighbor"} {
					data.Values = append(data.Values, &px.ProxyValue{Itemid: item.Itemid, Key: item.Key, SampleId: id, Clock: row.Clock, Value: "1"})
				}
			}
		}
	}
	if len(data.Values) != 2 {
		t.Fatal("metric assignment")
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "LOCK TABLE vm_logs IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		report
		err error
	}
	done := make(chan outcome, 1)
	go func() { r, err := s.write(ctx, src, "cross-type", []protocol.LogEntry{row}); done <- outcome{r, err} }()
	for {
		var blocked bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_locks WHERE relation='vm_logs'::regclass AND NOT granted)").Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case r := <-done:
			t.Fatal("premature", r.report, r.err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	stream, err := proxy.SendData(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(data); err != nil {
		t.Fatal(err)
	}
	ack, err := stream.CloseAndRecv()
	if err != nil || len(ack.Results) != 2 || ack.Results[0].Status != px.SampleResult_rejected || ack.Results[0].Reason != "sample_id_conflict" || ack.Results[1].Status != px.SampleResult_stored {
		t.Fatal(ack, err)
	}
	var visible bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM log_receipts WHERE sample_id=$1)", row.SampleID).Scan(&visible); err != nil || visible {
		t.Fatal("partial receipt", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.processed != 1 {
			t.Fatal(r.report, r.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	t.Log("metric rejected, neighbor stored, log stored after commit")
}
