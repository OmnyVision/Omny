package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/worker"
)

type spyLeases struct {
	ids   []string
	err   error
	reads int
	lost  atomic.Bool
}

func (s *spyLeases) AcquireWorkerLease(context.Context, string, int64) (string, bool, error) {
	return "token", !s.lost.Load(), nil
}
func (s *spyLeases) RenewWorkerLease(context.Context, string, string, int64) (bool, error) {
	return !s.lost.Load(), nil
}
func (s *spyLeases) ListActiveWorkerIDs(context.Context) ([]string, error) {
	s.reads++
	return s.ids, s.err
}

func pollFixture(n int) *Scheduler {
	c := cache.New()
	c.AddHost(model.Host{HostID: 1})
	for i := range n {
		c.AddItem(model.Item{ItemID: uint64(i + 1), HostID: 1, Type: model.ItemTypeAgent})
	}
	return New(c, nil, nil, zerolog.Nop(), time.Second, 1)
}

func TestLeaseReadsPerPass(t *testing.T) {
	for _, n := range []int{0, 1, 1000, 10000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := pollFixture(n)
			spy := &spyLeases{ids: []string{"a"}}
			s.SetManager(worker.NewManager(spy, "a", 30*time.Second))
			polls := 0
			poll := func(context.Context, model.Item) bool { polls++; return true }
			s.pollOnce(t.Context(), poll)
			wantReads := min(n, 1)
			if spy.reads != wantReads || polls != n {
				t.Fatalf("reads=%d polls=%d", spy.reads, polls)
			}
			spy.ids = []string{"0", "a"}
			polls = 0
			s.pollOnce(t.Context(), poll)
			want := 0
			if worker.HashHostID(1)%2 == 1 {
				want = n
			}
			if spy.reads != 2*wantReads || polls != want {
				t.Fatal(spy.reads, polls, want)
			}
			for _, ids := range [][]string{nil, {"b"}} {
				spy.ids = ids
				polls = 0
				s.pollOnce(t.Context(), poll)
				if polls != 0 {
					t.Fatal("polls with invalid snapshot", polls)
				}
			}
			spy.ids = []string{"a"}
			spy.err = errors.New("read failed")
			s.pollOnce(t.Context(), poll)
			if polls != 0 {
				t.Fatal("used stale ownership")
			}
			before := spy.reads
			spy.lost.Store(true)
			s.pollOnce(t.Context(), poll)
			if spy.reads != before || polls != 0 {
				t.Fatal("polled after lease loss")
			}
			s.SetManager(nil)
			s.pollOnce(t.Context(), poll)
			if spy.reads != before || polls != n {
				t.Fatal("unsharded pass", spy.reads, polls)
			}
		})
	}
}

func TestLossCancelsInFlightPoll(t *testing.T) {
	s := pollFixture(10)
	spy := &spyLeases{ids: []string{"a"}}
	s.SetManager(worker.NewManager(spy, "a", 3*time.Second))
	calls := 0
	s.pollOnce(t.Context(), func(ctx context.Context, _ model.Item) bool {
		calls++
		spy.lost.Store(true)
		<-ctx.Done()
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("lease loss: %v", ctx.Err())
		}
		return false
	})
	if calls != 1 || spy.reads != 1 {
		t.Fatal(calls, spy.reads)
	}
}

func TestDependentNotPollable(t *testing.T) {
	if isPollable(model.ItemTypeDependent) || !isPollable(model.ItemTypeCalculated) || !isPollable(model.ItemTypeAggregate) {
		t.Fatal("unexpected polling registry")
	}
}
