package trapper

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/schedule"
	"omny.dev/proxy/internal/spool"
)

func TestActiveAdmissionAndLegacyCounts(t *testing.T) {
	for _, format := range []protocol.Format{protocol.Line, protocol.ZBXD} {
		t.Run(string(format), func(t *testing.T) { testActiveAdmission(t, format) })
	}
}

func testActiveAdmission(t *testing.T, format protocol.Format) {
	path := filepath.Join(t.TempDir(), "spool")
	s, err := spool.Open(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sched := schedule.New(path+".snapshot", "west")
	tr := New(s, sched, zerolog.Nop())
	call := func(req, resp any) {
		t.Helper()
		client, server := net.Pipe()
		defer client.Close()
		client.SetDeadline(time.Now().Add(time.Second))
		go tr.Handle(server)
		if err := (protocol.Reply{Writer: client, Format: format}).JSON(req); err != nil {
			t.Fatal(err)
		}
		b, err := format.Read(client, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(b, resp); err != nil {
			t.Fatal(err)
		}
	}
	var cold protocol.ActiveChecksResponse
	call(protocol.ActiveChecksRequest{Request: "active checks", Host: "vm"}, &cold)
	if cold.Response == "success" {
		t.Fatal(cold)
	}
	cfg := &pb.ProxyConfig{Hosts: []*pb.ProxyHost{{Hostid: 7, Name: "vm", Items: []*pb.ProxyItem{{Itemid: 4, Type: 7, Key: "log", Delay: "30"}}}}}
	b, _ := json.Marshal(cfg.Hosts)
	hash := sha256.Sum256(b)
	cfg.ConfigId = fmt.Sprintf("%x", hash[:8])
	if err := sched.Apply(cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	req := protocol.AgentDataRequest{Request: "agent data", BatchID: "batch", Host: "vm", Data: []protocol.AgentData{{Key: "log", Value: "event", SampleID: "A", Clock: 10, NS: 45, LastLogSize: 91, Severity: 3}, {Key: "absent", SampleID: "B", Clock: 10}}}
	if format == protocol.ZBXD {
		req.Data[0].Key = ""
		req.Data[0].ItemID = 4
	}
	var ack protocol.InfoResponse
	call(req, &ack)
	if ack.BatchID != "batch" || len(ack.Results) != 2 || ack.Results[0].Status != "stored" || ack.Results[1].Status != "retry" {
		t.Fatal(ack)
	}
	batch, err := s.NextUnseen(nil)
	if err != nil {
		t.Fatal(err)
	}
	e := batch.Entries[0]
	if e.HostID != 7 || e.ConfigID != cfg.ConfigId || e.Value.ItemID != 4 || e.Value.SampleID != "A" || e.Value.NS != 45 || e.Value.LastLogSize != 91 {
		t.Fatal(e)
	}
	req.Request = "sender data"
	req.Data[0].Key = "log"
	req.Data[0].ItemID = 0
	req.BatchID = ""
	req.Data[0].SampleID = ""
	req.Data[1].SampleID = ""
	var legacy protocol.InfoResponse
	call(req, &legacy)
	if legacy.Response != "failed" || !strings.Contains(legacy.Info, "processed: 1; failed: 1; total: 2") {
		t.Fatal(legacy)
	}
}

func TestLogAdmissionSurvivesRestart(t *testing.T) {
	t.Run("with route", func(t *testing.T) { checkLogAdmission(t, "logs.test:9090") })
	t.Run("without route", func(t *testing.T) { checkLogAdmission(t, "") })
}

func checkLogAdmission(t *testing.T, address string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "spool")
	s, err := spool.Open(path, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	sched := schedule.New(path+".cfg", "test")
	cfg := &pb.ProxyConfig{LogsAddress: address, SupportsSampleResults: true, Hosts: []*pb.ProxyHost{{Name: "vm", Hostid: 42, AcceptsLogs: true}}}
	raw, _ := json.Marshal(cfg.Hosts)
	sum := sha256.Sum256(raw)
	cfg.ConfigId = fmt.Sprintf("%x", sum[:8])
	if err = sched.Apply(cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	tr := New(s, sched, zerolog.Nop())
	checksClient, checksServer := net.Pipe()
	defer checksClient.Close()
	checksClient.SetDeadline(time.Now().Add(3 * time.Second))
	go tr.Handle(checksServer)
	if err := json.NewEncoder(checksClient).Encode(protocol.ActiveChecksRequest{Request: "active checks", Host: "vm"}); err != nil {
		t.Fatal(err)
	}
	var checks protocol.ActiveChecksResponse
	if err := json.NewDecoder(checksClient).Decode(&checks); err != nil || !checks.SupportsSampleResults ||
		checks.SupportsLogResults != (address != "") || checks.LogsAddress != "" {
		t.Fatal(checks, err)
	}
	client, server := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	go tr.Handle(server)
	input := protocol.LogEntry{SampleID: "line", Source: "syslog", Message: "marker", Clock: 10, NS: 42, Severity: "WARN"}
	req := protocol.LogDataRequest{Request: "log data", BatchID: "batch", Host: "vm", Data: []protocol.LogEntry{input}}
	if err = json.NewEncoder(client).Encode(req); err != nil {
		t.Fatal(err)
	}
	var ack protocol.InfoResponse
	if err = json.NewDecoder(client).Decode(&ack); err != nil || len(ack.Results) != 1 || ack.BatchID != "batch" {
		t.Fatal(err, ack)
	}
	if address == "" {
		b, err := s.NextUnseen(nil)
		if ack.Results[0].Status != "retry" || ack.Results[0].Reason != "log_route_unavailable" || b != nil || err != nil {
			t.Fatal(ack, b, err)
		}
		s.Close()
		return
	}
	if ack.Results[0].Status != "stored" {
		t.Fatal(ack)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = spool.Open(path, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b, err := s.NextUnseen(nil)
	if err != nil || b == nil || len(b.Entries) != 1 {
		t.Fatal(b, err)
	}
	frame := b.Entries[0].Fragment(b.ID)
	if frame.Hostid != 42 || frame.ConfigId != cfg.ConfigId || len(frame.Values) != 0 || len(frame.Logs) != 1 {
		t.Fatal(frame)
	}
	l := frame.Logs[0]
	if l.SampleId != input.SampleID || l.Clock != input.Clock || l.Ns != input.NS || l.Severity != input.Severity || l.Message != input.Message || l.Source != input.Source {
		t.Fatal(l)
	}
}
