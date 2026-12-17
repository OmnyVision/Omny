package verify

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	pb "omny.dev/proto/logs/v1"
	px "omny.dev/proto/proxy/v1"
)

// The two invocations use the same assignment. Only the first phase can
// contact Server. No payload or assignment refresh is needed to finish offline.
func TestOfflineIdentityAndAssignment(t *testing.T) {
	phase := os.Getenv("AUTONOMY_PHASE")
	if phase == "" {
		t.Skip("verify-logs-autonomy")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	file := os.Getenv("AUTONOMY_ASSIGNMENT")
	if phase == "configure" {
		id := proxyConfig(t, ctx, "proxy", "stage2-proxy")
		if err := os.WriteFile(file+".clock", []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	host, err := strconv.ParseUint(os.Getenv("STAGE2_HOST"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file + ".clock")
	if err != nil {
		t.Fatal(err)
	}
	clock, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	send := func(who, config string, want px.SampleResult_Status) {
		c := pb.NewLogsServiceClient(client(t, "STAGE2_RPC", who, "omny-logs"))
		row := &px.ProxyLog{SampleId: "proxy-reserved", Source: "fixture", Message: "reserved", Clock: clock}
		response, err := c.WriteProxy(ctx, &px.ProxyData{Host: "stage1-main", Hostid: host, ConfigId: config, BatchId: "legacy", Logs: []*px.ProxyLog{row}})
		if err != nil || response.BatchId != "legacy" || len(response.Results) != 1 || response.Results[0].Status != want {
			t.Fatalf("%s %s: %v %v", phase, who, response, err)
		}
	}
	if phase == "reserve" {
		send("proxy", string(data), px.SampleResult_retry)
		return
	}
	send("agent", string(data), px.SampleResult_rejected)
	send("proxy", "missing", px.SampleResult_retry)
	send("proxy", string(data), px.SampleResult_stored)
}
