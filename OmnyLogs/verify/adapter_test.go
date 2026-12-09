package verify

import (
	"google.golang.org/protobuf/proto"
	"os"
	"strings"
	"testing"
	"time"

	px "omny.dev/proto/proxy/v1"
)

func TestMixedAdapter(t *testing.T) {
	scenario := os.Getenv("STAGE3_SCENARIO")
	if scenario == "" {
		t.Skip("requires stage 3 stand")
	}
	client := px.NewProxyServiceClient(client(t, "STAGE2_SERVER_RPC", "proxy", "omny-server"))
	ctx := t.Context()
	cfg, err := client.GetConfig(ctx, &px.ProxyConfigRequest{Name: "stage2-proxy", SupportsLogs: true})
	must(t, cfg, err)
	var host *px.ProxyHost
	var item *px.ProxyItem
	for _, h := range cfg.Hosts {
		for _, i := range h.Items {
			if i.Key == "stage1-metric" {
				host = h
				item = i
			}
		}
	}
	if item == nil {
		t.Fatal("missing snapshot assignment")
	}
	now := time.Now().Unix()
	logID, metricID := scenario+"-log", scenario+"-metric"
	if scenario == "conflict" {
		metricID = logID
	}
	stream, err := client.SendData(ctx)
	must(t, stream, err)
	frame := func() *px.ProxyData {
		return &px.ProxyData{Host: host.Name, Hostid: host.Hostid, BatchId: "mixed", ConfigId: cfg.ConfigId}
	}
	logs, values := frame(), frame()
	logs.Logs = []*px.ProxyLog{{SampleId: logID, Message: logID, Source: "test", Clock: now}}
	values.Values = []*px.ProxyValue{{SampleId: metricID, Key: item.Key, Itemid: item.Itemid, Clock: now, Value: "1"}}
	if scenario == "size" {
		logs.Logs[0].Message = strings.Repeat("x", 1<<20-1024)
		logs.Logs[0].Message += strings.Repeat("x", (1<<20)-proto.Size(logs))
		if proto.Size(logs) != 1<<20 {
			t.Fatal("invalid size fixture")
		}
		if err := stream.Send(logs); err != nil {
			t.Fatal(err)
		}
		ack, err := stream.CloseAndRecv()
		must(t, ack, err)
		if ack.Processed != 1 || len(ack.Results) != 1 || ack.Results[0].Status != px.SampleResult_stored {
			t.Fatal(ack)
		}
		return
	}
	if scenario == "malformed" {
		values.BatchId = "changed"
		if err := stream.Send(logs); err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(values); err != nil {
			t.Fatal(err)
		}
		if _, err := stream.CloseAndRecv(); err == nil {
			t.Fatal("accepted inconsistent batch")
		}
		return
	}
	if err = stream.Send(logs); err == nil {
		err = stream.Send(values)
	}
	if err != nil {
		t.Fatal(err)
	}
	ack, err := stream.CloseAndRecv()
	must(t, ack, err)
	if !ack.Success || ack.BatchId != "mixed" {
		t.Fatal(ack)
	}
	if scenario == "conflict" {
		if len(ack.Results) != 1 || ack.Total != 1 || ack.Processed != 0 || ack.Failed != 1 || ack.Results[0].Reason != "sample_id_conflict" {
			t.Fatal(ack)
		}
		return
	}
	wantLog, wantMetric := px.SampleResult_stored, px.SampleResult_stored
	switch scenario {
	case "logs-off":
		wantLog = px.SampleResult_retry
	case "metric-off":
		wantMetric = px.SampleResult_retry
	}
	if len(ack.Results) != 2 || ack.Total != 2 || ack.Processed != 1 || ack.Failed != 1 || ack.Results[0].SampleId != logID || ack.Results[0].Status != wantLog || ack.Results[1].SampleId != metricID || ack.Results[1].Status != wantMetric {
		t.Fatal(ack)
	}
}
