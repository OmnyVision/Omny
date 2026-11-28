package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"omny.dev/migrate/internal/omny"
	"omny.dev/migrate/internal/zabbix"
	"omny.dev/pkg/protocol"
)

func TestCheckpointBoundaries(t *testing.T) {
	t.Setenv("OMNY_TOKEN", "test-token")
	path := filepath.Join(t.TempDir(), "state")
	report, err := os.Create(path + ".report.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer report.Close()
	c := checkpoint{Operation: "job"}
	if err = save(path, &c); err != nil {
		t.Fatal(err)
	}
	keys := map[uint64]uint64{1: 7}
	rows := []sourceRow{{value: zabbix.ZHistory{ItemID: 9}, bytes: 10}, {value: zabbix.ZHistory{ItemID: 1, Clock: 1}, bytes: 12}, {value: zabbix.ZHistory{ItemID: 1, Clock: 1}, bytes: 15}}
	partial := true
	var received []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Batch  string `json:"batch_id"`
			Values []omny.HistoryValue
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		ack := omny.ImportAck{BatchID: req.Batch}
		for i, v := range req.Values {
			received = append(received, v.SampleID)
			if !partial || i == 0 {
				ack.Results = append(ack.Results, protocol.SampleResult{SampleID: v.SampleID, Status: "stored"})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"result": ack})
	}))
	defer s.Close()
	client, err := omny.New(s.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = deliver(context.Background(), client, path, &c, keys, rows, report); err == nil {
		t.Fatal("missing ack allowed")
	}
	disk, err := readCheckpoint(path)
	if err != nil || disk.Row != 2 || disk.Offset != 22 || disk.Skipped != 1 || disk.Stored != 1 || disk.ReportOffset == 0 {
		t.Fatal(disk, err)
	}
	partial = false
	// Simulate a local failure after the positive acknowledgement, before the atomic rename.
	if err = deliver(context.Background(), client, path+"/invalid", &disk, keys, rows[2:], report); err == nil || disk.Row != 2 {
		t.Fatal("failed save advanced cursor")
	}
	disk, err = readCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = deliver(context.Background(), client, path, &disk, keys, rows[2:], report); err != nil {
		t.Fatal(err)
	}
	if disk.Row != 3 || disk.Stored != 2 || len(received) != 4 || received[1] != "job-3" || received[1] != received[2] || received[2] != received[3] {
		t.Fatal(disk, received)
	}
}
