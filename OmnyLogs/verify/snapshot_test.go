package verify

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"omny.dev/logs/internal/config"
	"omny.dev/logs/internal/ingest"
	"omny.dev/logs/internal/snapshot"
	pb "omny.dev/proto/logs/v1"
	px "omny.dev/proto/proxy/v1"
)

func TestAccessSnapshotAuthorizationAndParity(t *testing.T) {
	phase := os.Getenv("SNAPSHOT_PHASE")
	stage := phase
	if stage == "moved" {
		phase = "agent-b"
	}
	if phase == "separate" || stage == "reused" || stage == "revoked" {
		phase = "agent"
	}
	if phase == "" {
		t.Skip("verify-logs-snapshot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if phase == "legacy" {
		conn := client(t, "SNAPSHOT_ADDR", "omny-logs", "omny-server")
		if _, err := pb.NewLogsControlClient(conn).Changes(ctx, &pb.Cursor{}); err != nil {
			t.Fatal(err)
		}
		reader := snapshot.New(nil)
		err := reader.Refresh(ctx, pb.NewAccessSnapshotsClient(conn))
		if status.Code(err) != codes.Unimplemented || reader.LookupLocal(ctx, 1).Category != snapshot.Unknown {
			t.Fatal(err)
		}
		return
	}
	for _, noCert := range []bool{true, false} {
		cfg := profile(t, "omny-logs", "omny-server")
		if noCert {
			cfg.Certificates = nil
		} else {
			cfg.RootCAs = x509.NewCertPool()
		}
		conn, err := grpc.NewClient(os.Getenv("SNAPSHOT_ADDR"), grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
		if err != nil {
			t.Fatal(err)
		}
		err = snapshot.New(nil).Refresh(ctx, pb.NewAccessSnapshotsClient(conn))
		conn.Close()
		if status.Code(err) != codes.Unavailable && status.Code(err) != codes.Unauthenticated {
			t.Fatalf("invalid TLS %v", err)
		}
	}
	for _, who := range []string{"agent", "proxy"} {
		stream, err := pb.NewAccessSnapshotsClient(client(t, "SNAPSHOT_ADDR", who, "omny-server")).Fetch(ctx, &pb.AccessRequest{Challenge: make([]byte, 32)})
		if err == nil {
			_, err = stream.Recv()
		}
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("unexpected service access %v", err)
		}
	}
	db, e := pgxpool.New(ctx, os.Getenv("SNAPSHOT_WRITER"))
	must(t, db, e)
	defer db.Close()
	reader := snapshot.New(db)
	if reader.LookupLocal(ctx, 1).Category != snapshot.Unknown {
		t.Fatal("restart trusted")
	}
	conn := client(t, "SNAPSHOT_ADDR", "omny-logs", "omny-server")
	ctl := pb.NewLogsControlClient(conn)
	dir := os.Getenv("STAGE2_CERTS")
	if stage == "agent" || stage == "moved" {
		who, name, file := "proxy", "stage2-proxy", "c1"
		if stage == "moved" {
			who, name, file = "proxy-q", "proxy-q", "c2"
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(proxyConfig(t, ctx, who, name)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := reader.Refresh(ctx, pb.NewAccessSnapshotsClient(conn)); err != nil {
		if phase == "stale" && status.Code(err) == codes.Unavailable {
			return
		}
		t.Fatal(err)
	}
	if phase == "stale" {
		t.Fatal("obsolete publisher")
	}
	id := int64(count(t, db, "SELECT hostid FROM log_hosts WHERE revision>0 ORDER BY hostid LIMIT 1"))
	reused := stage == "reused" || stage == "revoked"
	c1, e := os.ReadFile(filepath.Join(dir, "c1"))
	if e != nil {
		t.Fatal(e)
	}
	c2, _ := os.ReadFile(filepath.Join(dir, "c2"))
	type test struct {
		s    *pb.Source
		want snapshot.Category
		code codes.Code
	}
	var tests []test
	identities := map[string]snapshot.Identity{}
	for _, who := range []string{"agent", "agent-b", "proxy", "proxy-q"} {
		profileTLS := profile(t, who, "omny-server")
		raw := profileTLS.Certificates[0].Certificate[0]
		leaf, err := x509.ParseCertificate(raw)
		if err != nil {
			t.Fatal(err)
		}
		chains, err := leaf.Verify(x509.VerifyOptions{Roots: profileTLS.RootCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
		if err != nil {
			t.Fatal(err)
		}
		fp := sha256.Sum256(raw)
		key := hex.EncodeToString(fp[:])
		identities[key] = snapshot.VerifiedIdentity(tls.ConnectionState{VerifiedChains: chains})
		for _, name := range []string{"stage1-main", "Stage1-main", "absent"} {
			tc := test{&pb.Source{Name: name, Fingerprint: key}, snapshot.Denied, codes.PermissionDenied}
			if name == "stage1-main" && who == phase {
				tc.want = snapshot.Known
				tc.code = codes.OK
			}
			if !reused || tc.want != snapshot.Known {
				tests = append(tests, tc)
			}
		}
		if reused && who == "agent" {
			source := &pb.Source{Name: "stage1-main", Fingerprint: key}
			online, err := ctl.Resolve(ctx, source)
			if err != nil || online.Hostid <= id || online.Deleted {
				t.Fatal("online reuse", online, err)
			}
			if d := reader.ResolveLocal(ctx, source, identities[key]); d.Reason != "incarnation_unconfirmed" {
				t.Fatal(d)
			}
		}
		if who == "proxy" || who == "proxy-q" {
			for _, keyID := range []string{string(c1), string(c2)} {
				if keyID == "" {
					continue
				}
				tc := test{&pb.Source{Name: "stage1-main", Fingerprint: key, Proxied: true, Hostid: id, ConfigId: keyID}, snapshot.Unknown, codes.Unavailable}
				if who == "proxy" && stage == "revoked" {
					tc.want = snapshot.Denied
					tc.code = codes.PermissionDenied
				} else if who == "proxy" && keyID == string(c1) || who == "proxy-q" && keyID == string(c2) {
					tc.want = snapshot.Known
					tc.code = codes.OK
				}
				tests = append(tests, tc)
			}
		}
		if who == "proxy" && stage != "revoked" {
			tests = append(tests, test{&pb.Source{Name: "stage1-main", Fingerprint: key, Proxied: true, Hostid: id, ConfigId: "future"}, snapshot.Unknown, codes.Unavailable})
		}
	}
	for _, tc := range tests {
		host, err := ctl.Resolve(ctx, tc.s)
		if status.Code(err) != tc.code || tc.want == snapshot.Known && (host.Hostid != id || host.Deleted != reused) {
			t.Fatalf("online %v %v", host, err)
		}
	}
	host, err := ctl.Lookup(ctx, &pb.HostKey{Hostid: id})
	if err != nil || host.Hostid != id || host.Deleted != reused {
		t.Fatal(host, err)
	}
	conn.Close()
	for _, tc := range tests {
		d := reader.ResolveLocal(ctx, tc.s, identities[tc.s.Fingerprint])
		if d.Category != tc.want || tc.want == snapshot.Known && (d.HostID != id || d.Deleted != reused) || tc.want == snapshot.Unknown && d.Reason != "assignment_unavailable" || tc.want == snapshot.Denied && d.Reason != "source_mismatch" {
			t.Fatalf("local %+v expected %s", d, tc.want)
		}
	}
	d := reader.LookupLocal(ctx, id)
	if d.Category != snapshot.Known || d.HostID != id || d.Deleted != reused {
		t.Fatal(d)
	}
	t.Logf("phase=%s host=%d generation=%d deadline=%s", phase, id, d.Generation, d.Until.UTC())
}

func TestSnapshotDoesNotEnableOfflineIO(t *testing.T) {
	port := os.Getenv("SNAPSHOT_OFFLINE")
	if port == "" {
		t.Skip("verify-logs-snapshot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := filepath.Join(os.Getenv("STAGE2_CERTS"), "omny-logs")
	cfg := config.Config{WriterDSN: os.Getenv("STAGE2_LOGS_DSN"), MaxConns: 2, Control: "127.0.0.1:" + port, CA: filepath.Join(dir, "ca.crt"), Cert: filepath.Join(dir, "tls.crt"), Key: filepath.Join(dir, "tls.key")}
	s, closeAll, err := ingest.Open(ctx, cfg)
	if closeAll != nil {
		closeAll()
	}
	if s != nil || status.Code(err) != codes.Unavailable {
		t.Fatalf("Open without Sync %v", err)
	}
}

func proxyConfig(t *testing.T, ctx context.Context, who, name string) string {
	t.Helper()
	c := px.NewProxyServiceClient(client(t, "SNAPSHOT_ADDR", who, "omny-server"))
	cfg, err := c.GetConfig(ctx, &px.ProxyConfigRequest{Name: name, SupportsLogs: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range cfg.Hosts {
		if h.Name == "stage1-main" && h.AcceptsLogs {
			return cfg.ConfigId
		}
	}
	t.Fatal("missing proxy grant")
	return ""
}
