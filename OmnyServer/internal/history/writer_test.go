package history

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Управляемая задержка commit и отказ хранилища.
type testStore struct {
	store.Store
	commit func(context.Context, []store.Sample) ([]store.Outcome, error)
}

func (s testStore) CommitSamples(ctx context.Context, v []store.Sample) ([]store.Outcome, error) {
	return s.commit(ctx, v)
}

func TestBatchShape(t *testing.T) {
	s := store.Sample{ID: "a", Hash: [32]byte{1}}
	different := s
	different.Hash[0]++
	unique, err := prepare("batch", []store.Sample{s, s, different, {ID: "b"}})
	if err != nil || len(unique) != 2 || unique[0].Reason != "sample_id_conflict" || unique[1].ID != "b" {
		t.Fatalf("unexpected results %v %v", unique, err)
	}
	for _, test := range []struct {
		batch  string
		values []store.Sample
	}{{"", []store.Sample{s}}, {"b", []store.Sample{{}}}, {strings.Repeat("a", 129), nil}, {"", make([]store.Sample, MaxSamples+1)}} {
		if _, err := prepare(test.batch, test.values); err == nil {
			t.Fatal("accepted invalid batch")
		}
	}
	if _, err := prepare("", make([]store.Sample, MaxSamples)); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForCommitAndLimit(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	w := NewWriter(testStore{commit: func(ctx context.Context, s []store.Sample) ([]store.Outcome, error) {
		close(entered)
		<-release
		return nil, errors.New("commit unknown")
	}}, zerolog.Nop())
	for range cap(w.slots) {
		if !w.Acquire() {
			t.Fatal("unexpected admission failure")
		}
	}
	if w.Acquire() {
		t.Fatal("unbounded admission")
	}
	result := make(chan Report, 1)
	go func() { r, _ := w.Write(t.Context(), "batch", []store.Sample{{ID: "a"}}); result <- r }()
	<-entered
	select {
	case <-result:
		t.Fatal("ack before commit")
	default:
	}
	close(release)
	r := <-result
	if r.Processed != 0 || r.Failed != 1 || r.Results[0].Status != "retry" {
		t.Fatal(r)
	}
	for range cap(w.slots) {
		w.Release()
	}
	w.Shutdown(t.Context())
	if w.Acquire() {
		t.Fatal("admitted after shutdown")
	}
}

func TestPollJournalRestart(t *testing.T) {
	dir := t.TempDir()
	var previous string
	w := NewWriter(testStore{commit: func(ctx context.Context, s []store.Sample) ([]store.Outcome, error) {
		previous = s[0].ID
		return nil, errors.New("offline")
	}}, zerolog.Nop())
	journal, err := OpenJournal(dir, w)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(model.HistoryValue{ItemID: 7, Clock: 100, Value: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.replay(t.Context()); err == nil {
		t.Fatal("expected retry")
	}
	var delivered string
	w = NewWriter(testStore{commit: func(ctx context.Context, s []store.Sample) ([]store.Outcome, error) {
		delivered = s[0].ID
		return []store.Outcome{{SampleResult: protocol.SampleResult{SampleID: delivered, Status: "stored"}}}, nil
	}}, zerolog.Nop())
	journal, err = OpenJournal(dir, w)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.replay(t.Context()); err != nil {
		t.Fatal(err)
	}
	if delivered == "" || delivered != previous {
		t.Fatalf("changed sample ID: %q %q", previous, delivered)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(matches) != 0 {
		t.Fatal(matches)
	}
}

func TestIndependentRequestResults(t *testing.T) {
	w := NewWriter(testStore{commit: func(ctx context.Context, samples []store.Sample) ([]store.Outcome, error) {
		out := make([]store.Outcome, len(samples))
		for i, s := range samples {
			out[i].SampleResult = protocol.SampleResult{SampleID: s.ID, Status: "stored"}
		}
		return out, nil
	}}, zerolog.Nop())
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := string(rune('a' + i%12))
			r, err := w.Write(t.Context(), "batch", []store.Sample{{ID: id}})
			if err != nil || len(r.Results) != 1 || r.Results[0].SampleID != id {
				t.Errorf("result for %s: %v %v", id, r, err)
			}
		}()
	}
	wg.Wait()
}

func TestCanonicalMetric(t *testing.T) {
	c := cache.New()
	c.AddHost(model.Host{HostID: 1, Name: "vm"})
	c.AddItem(model.Item{HostID: 1, ItemID: 2, Key: "cpu"})
	v := protocol.AgentData{Host: "vm", Key: "cpu", SampleID: "a", Clock: 100, Value: "4", Mtime: 24}
	direct := Metric(c, v, 0, 0)
	v.Host = ""
	v.Key = ""
	proxy := Metric(c, v, 1, 2)
	if direct.Hash != proxy.Hash || direct.Address != proxy.Address {
		t.Fatal("route changed canonical metric")
	}
	v.Mtime++
	if Metric(c, v, 1, 2).Hash == direct.Hash {
		t.Fatal("missing log metadata from hash")
	}
	v.Host = "other"
	if Metric(c, v, 1, 2).Reason != "source_mismatch" {
		t.Fatal("accepted foreign host")
	}
}

func TestRestrictedSource(t *testing.T) {
	cert := &x509.Certificate{Raw: []byte("client-one")}
	sum := sha256.Sum256(cert.Raw)
	config := map[string][]string{hex.EncodeToString(sum[:]): {"vm"}}
	if _, ok := AllowedHosts(config, &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}); ok {
		t.Fatal("unverified certificate")
	}
	hosts, ok := AllowedHosts(config, &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}})
	if !ok {
		t.Fatal("verified source denied")
	}
	sample := store.Sample{Address: store.Address{Host: "other"}}
	Authorize(&sample, hosts)
	if sample.Reason != "source_mismatch" {
		t.Fatal(sample)
	}
}

func TestCancelledCallerKeepsWriteBounded(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	w := NewWriter(testStore{commit: func(ctx context.Context, s []store.Sample) ([]store.Outcome, error) {
		close(started)
		<-finish
		return []store.Outcome{{SampleResult: protocol.SampleResult{SampleID: "a", Status: "stored"}}}, nil
	}}, zerolog.Nop())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan Report)
	go func() { r, _ := w.Write(ctx, "batch", []store.Sample{{ID: "a"}}); done <- r }()
	<-started
	cancel()
	if r := <-done; r.Results[0].Status != "retry" {
		t.Fatal(r)
	}
	if len(w.pendingSlots) != 1 {
		t.Fatal("released transaction budget before commit")
	}
	close(finish)
	w.Shutdown(t.Context())
	if len(w.pendingSlots) != 0 {
		t.Fatal("unfinished transaction")
	}
}
