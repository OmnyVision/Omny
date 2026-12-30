//go:build integration && cgo

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/health"
	"omny.dev/pkg/protocol"
)

func TestIS11StatusUnderWrites(t *testing.T) {
	r, q, _ := testReader(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var samples atomic.Int64
	r.sample = func(ctx context.Context) (outbox.Status, error) {
		samples.Add(1)
		return q.Sample(ctx)
	}
	runReader(t, r)
	mux := http.NewServeMux()
	mux.Handle("/", health.New().Handler())
	mux.Handle("/status", r)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := srv.Client()
	client.Timeout = time.Second
	<-r.first
	started := time.Now()
	var readers sync.WaitGroup
	for range 2 {
		readers.Go(func() {
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for range 20 {
				select {
				case <-ctx.Done():
					t.Error(ctx.Err())
					return
				case <-tick.C:
				}
				resp, err := client.Get(srv.URL + "/status")
				if err != nil {
					t.Error(err)
					return
				}
				var view statusResponse
				err = json.NewDecoder(resp.Body).Decode(&view)
				checkClose(t, resp.Body)
				if err != nil || resp.StatusCode != 200 || view.Age >= maxAge.Milliseconds() || view.Stale {
					t.Errorf("status=%d age=%d err=%v", resp.StatusCode, view.Age, err)
					return
				}
			}
		})
	}
	var writes int
	for time.Since(started) < time.Second {
		id := fmt.Sprint(writes)
		if err := q.Append(ctx, "agent data", id, []byte("0"), nil, 0); err != nil {
			t.Fatal(err)
		}
		ack := protocol.InfoResponse{Response: "success", BatchID: id, Results: []protocol.SampleResult{{SampleID: id, Status: "stored"}}}
		if err := q.Apply(ctx, id, []outbox.Record{{ID: id}}, ack); err != nil {
			t.Fatal(err)
		}
		writes++
	}
	readers.Wait()
	st, err := q.Status(ctx)
	if err != nil || st.Bytes != 0 || st.Lost != 0 || st.Metrics.ACK == nil || writes == 0 {
		t.Fatal(st, err)
	}
	if n := samples.Load(); n < 3 || n > 2+int64(time.Since(started)/sampleInterval) {
		t.Fatal("samples", n)
	}
	t.Logf("HTTP 200=40 samples=%d committed=%d pending=0", samples.Load(), writes)
}
