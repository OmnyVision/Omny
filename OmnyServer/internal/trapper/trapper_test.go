package trapper

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"omny.dev/server/internal/model"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/store"
)

type offline struct{ store.Store }

func (offline) CommitSamples(context.Context, []store.Sample) ([]store.Outcome, error) {
	return nil, errors.New("offline")
}

func TestTrapperAcknowledgements(t *testing.T) {
	tr := New(cache.New(), history.NewWriter(offline{}, zerolog.Nop()), zerolog.Nop())
	send := func(request string) protocol.InfoResponse {
		reader, server := net.Pipe()
		defer reader.Close()
		go tr.handle(server)
		if _, err := reader.Write([]byte(request + "\n")); err != nil {
			t.Fatal(err)
		}
		var ack protocol.InfoResponse
		if err := json.NewDecoder(reader).Decode(&ack); err != nil {
			t.Fatal(err)
		}
		return ack
	}
	if ack := send(`{"request":"log data","host":"vm","batch_id":"b","data":[]}`); ack.Response != "failed" || len(ack.Results) != 0 {
		t.Fatal(ack)
	}
	for _, kind := range []string{"agent data", "sender data"} {
		request := `{"request":"` + kind + `","host":"vm","batch_id":"b","data":[{"sample_id":"a","host":"vm","key":"k","value":"1"}]}`
		ack := send(request)
		if ack.BatchID != "b" || len(ack.Results) != 1 || ack.Results[0].SampleID != "a" || ack.Results[0].Status != "retry" {
			t.Fatal(ack)
		}
	}
	if ack := send(`{"request":"agent data","data":[{"host":"vm","key":"k"}]}`); ack.Response != "failed" || !strings.Contains(ack.Info, "processed: 0") {
		t.Fatal(ack)
	}
	if ack := send(`{"request":"agent data","batch_id":"b","data":[{}]}`); ack.Response != "failed" || len(ack.Results) != 0 {
		t.Fatal(ack)
	}
	if ack := send(`{"request":"agent data","data":[` + strings.Repeat("{},", history.MaxSamples) + `{}]}`); ack.Response != "failed" {
		t.Fatal(ack)
	}
	if ack := send(strings.Repeat(" ", history.MaxBytes)); ack.Response != "failed" {
		t.Fatal(ack)
	}
}

type captureStore struct {
	store.Store
	samples []store.Sample
}

func (c *captureStore) CommitSamples(_ context.Context, samples []store.Sample) ([]store.Outcome, error) {
	c.samples = append(c.samples, samples...)
	out := make([]store.Outcome, len(samples))
	for i := range out {
		out[i].Status = "stored"
	}
	return out, nil
}

func TestFramedScheduleAndData(t *testing.T) {
	c := cache.New()
	c.AddHost(model.Host{HostID: 1, Name: "vm"})
	c.AddItem(model.Item{HostID: 1, ItemID: 42, Key: "agent.ping", Type: model.ItemTypeAgentActive, Delay: "30"})
	db := new(captureStore)
	tr := New(c, history.NewWriter(db, zerolog.Nop()), zerolog.Nop())
	exchange := func(req string, v any) {
		t.Helper()
		client, server := net.Pipe()
		defer client.Close()
		client.SetDeadline(time.Now().Add(time.Second))
		go tr.handle(server)
		if err := protocol.ZBXD.Write(client, []byte(req)); err != nil {
			t.Fatal(err)
		}
		b, err := protocol.ZBXD.Read(client, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	var checks protocol.ActiveChecksResponse
	exchange(`{"request":"active checks","host":"vm","version":"7.0.0","variant":2}`, &checks)
	if len(checks.Data) != 1 || checks.Data[0].ItemID != 42 || checks.Data[0].Key != "agent.ping" {
		t.Fatal(checks)
	}
	for _, req := range []string{
		`{"request":"agent data","host":"vm","data":[{"itemid":42,"value":"1","clock":123,"ns":4}]}`,
		`{"request":"sender data","data":[{"host":"vm","key":"agent.ping","value":"1","clock":123,"ns":4}]}`,
	} {
		var ack protocol.InfoResponse
		exchange(req, &ack)
		if ack.Response != "success" || !strings.Contains(ack.Info, "processed: 1; failed: 0") {
			t.Fatal(ack)
		}
	}
	for _, s := range db.samples {
		if s.Value.ItemID != 42 || s.Value.Clock != 123 || s.Value.NS != 4 || s.Value.Value != "1" {
			t.Fatal(s)
		}
	}
	var ack protocol.InfoResponse
	exchange(`{"request":"agent data","host":"other","data":[{"itemid":42,"value":"1"}]}`, &ack)
	if len(db.samples) != 2 || ack.Response != "failed" {
		t.Fatal(db.samples, ack)
	}
}
