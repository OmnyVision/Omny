package history

import (
	proxy "omny.dev/proto/proxy/v1"
	"testing"
)

func TestForwardAcknowledgement(t *testing.T) {
	b := &proxy.ProxyData{BatchId: "batch", Logs: []*proxy.ProxyLog{{SampleId: "a"}, {SampleId: "b"}}}
	response := func() *proxy.SendDataResponse {
		return &proxy.SendDataResponse{Success: true, BatchId: "batch", Total: 2, Processed: 1, Failed: 1, Results: []*proxy.SampleResult{{SampleId: "b", Status: proxy.SampleResult_retry}, {SampleId: "a", Status: proxy.SampleResult_stored}}}
	}
	got, ok := forwardResults(b, response())
	if !ok || got[0].SampleID != "a" || got[1].Status != "retry" {
		t.Fatal(got)
	}
	for _, change := range []func(*proxy.SendDataResponse){
		func(a *proxy.SendDataResponse) { a.BatchId = "wrong" }, func(a *proxy.SendDataResponse) { a.Results = a.Results[:1] },
		func(a *proxy.SendDataResponse) { a.Results[0].SampleId = "a" }, func(a *proxy.SendDataResponse) { a.Processed = 2; a.Failed = 0 },
		func(a *proxy.SendDataResponse) { a.Results[0].Status = proxy.SampleResult_unspecified },
	} {
		a := response()
		change(a)
		if _, ok := forwardResults(b, a); ok {
			t.Fatal("accepted malformed reply", a)
		}
	}
}
