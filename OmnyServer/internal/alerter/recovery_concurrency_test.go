package alerter

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

type historyBarrier struct {
	store.Store
	before           bool
	reached, release chan struct{}
	once             sync.Once
	reads            atomic.Int32
}

func (b *historyBarrier) pause(ctx context.Context) {
	b.once.Do(func() {
		close(b.reached)
		select {
		case <-ctx.Done():
		case <-b.release:
		}
	})
}

func (b *historyBarrier) QueryHistory(ctx context.Context, ids []uint64, from, till int64) ([]model.HistoryValue, error) {
	if b.before {
		b.pause(ctx)
	}
	b.reads.Add(1)
	v, err := b.Store.QueryHistory(ctx, ids, from, till)
	if !b.before {
		b.pause(ctx)
	}
	return v, err
}

func (f *fixture) waitFor(ctx context.Context, query string, want uint64) {
	f.Helper()
	for f.number(query) != want {
		select {
		case <-ctx.Done():
			f.Fatalf("timeout waiting for %s", query)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestAlertRecoveryOverlappingSamples(t *testing.T) {
	for _, initial := range []bool{false, true} {
		name := "open_then_recover"
		if initial {
			name = "recover_then_open"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			var workers sync.WaitGroup
			defer func() { cancel(); workers.Wait() }()
			first := 1
			if initial {
				f.open(f.tr)
				first = 0
			}
			f.sql("update triggers set expression='{h:k.last()}>0'")
			config := cache.New()
			f.check(config.Reload(ctx, f.Postgres))
			now := time.Now().Unix()
			start := func(db *store.Postgres, clock int64, value int, before bool) *historyBarrier {
				f.sql("insert into history(itemid,clock,value) values($1,$2,$3)", f.item, clock, value)
				f.sql("insert into ingest_jobs(itemid) values($1)", f.item)
				barrier := &historyBarrier{Store: db, before: before, reached: make(chan struct{}), release: make(chan struct{})}
				engine := trigger.NewEngine(barrier, config, zerolog.Nop())
				workers.Go(func() { db.RunIngestJobs(ctx, engine.ProcessItem, zerolog.Nop()) })
				select {
				case <-barrier.reached:
				case <-ctx.Done():
					t.Fatal("history not reached")
				}
				return barrier
			}
			a := start(f.Postgres, now-2, first, false)
			b := start(f.peer(), now-1, 1-first, true)
			close(a.release)
			f.waitFor(ctx, "select count(*) from ingest_jobs", 1)
			close(b.release)
			f.waitFor(ctx, "select count(*) from ingest_jobs", 0)
			if b.reads.Load() != 2 {
				t.Fatalf("expected a fresh history read, got %d reads", b.reads.Load())
			}
			open := f.number("select count(*) from problem where r_eventid is null")
			recoveries := f.number("select count(*) from events where value=0")
			if open != uint64(1-first) || recoveries != 1 {
				t.Fatalf("open=%d recoveries=%d", open, recoveries)
			}
			f.expect("select count(*)=1 from alert_event_jobs where recovery_of is not null")
		})
	}
}

func TestAlertRecoveryRetryDuringCleanup(t *testing.T) {
	for _, table := range []string{"events", "problem"} {
		t.Run(table, func(t *testing.T) {
			f := recoveryFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			o := f.open(f.tr)
			f.next(false)
			r := f.recoverOpening(o)
			f.next(false)
			id := f.number("update alerts set status=2,retries=5 where eventid=$1 returning alertid", r)
			// Retaining one row in the first batch must not stop later batches.
			f.sql(`with archived as (
 insert into events(objectid,clock,value) select i,1,1 from generate_series(100,399) i
 returning eventid,objectid), recovered as (
 insert into events(objectid,clock,value) select objectid,2,0 from archived returning eventid,objectid)
 insert into problem(eventid,objectid,clock,r_eventid,r_clock)
 select a.eventid,a.objectid,1,r.eventid,2 from archived a join recovered r using(objectid)`)
			peer := f.peer()
			cleanup := peer.CleanupEvents
			target := r
			if table == "problem" {
				cleanup = peer.CleanupClosedProblems
				target = o
			}
			tx, err := f.db.Begin(ctx)
			f.check(err)
			defer tx.Rollback(t.Context())
			_, err = tx.Exec(ctx, "select from "+table+" where eventid=$1 for update", target)
			f.check(err)
			done := make(chan error, 1)
			go func() { done <- cleanup(ctx, time.Now().Unix()+10) }()
			f.waitFor(ctx, "select count(*) from pg_stat_activity where pg_backend_pid()=any(pg_blocking_pids(pid))", 1)
			code := retryEndpoint(t, f)(auth.RoleAdmin, id)
			f.check(tx.Commit(ctx))
			f.check(<-done)
			if code != 200 {
				t.Fatal(code)
			}
			f.expect("select count(*)=1 from problem p join events e on e.eventid=p.r_eventid join alerts a on a.eventid=e.eventid where a.alertid=$1 and a.status=0", id)
			f.expect("select count(*)=0 from " + table + " where objectid between 100 and 399")
			if len(f.receive()) != 1 {
				t.Fatal("accepted retry lost")
			}
		})
	}
}

func TestAlertRecoveryDeletedUser(t *testing.T) {
	for _, channel := range []string{"webhook", "script", "smtp"} {
		for _, mode := range []string{"binding", "user", "direct"} {
			t.Run(channel+"/"+mode, func(t *testing.T) {
				f := recoveryFixture(t)
				f.sql("update media_types set type=$1", channel)
				if mode == "direct" {
					f.sql("update action_operations set userid=null")
				}
				o := f.open(f.tr)
				f.next(false)
				r := f.recoverOpening(o)
				f.next(false)
				switch mode {
				case "binding":
					f.sql("delete from user_media")
				case "user":
					f.sql("delete from users where username='receiver'")
				}
				var calls int
				a := New(f.peer(), zerolog.Nop())
				a.sender = senderFactory(sendFunc(func(m notification.Message) error {
					calls++
					if m.To != "" {
						t.Error("unexpected address")
					}
					return nil
				}))
				a.processPending(t.Context())
				if mode == "direct" && channel != "smtp" {
					if calls != 1 {
						t.Fatal(calls)
					}
					f.expect("select status=1 from alerts where eventid=$1", r)
				} else {
					if calls != 0 {
						t.Fatal("sent without recipient")
					}
					f.expect("select status=2 and last_error='missing_recipient' from alerts where eventid=$1", r)
				}
			})
		}
	}
}

func TestAlertRecoveryRetryAfterCleanup(t *testing.T) {
	f := recoveryFixture(t)
	ctx := t.Context()
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	f.next(false)
	id := f.number("update alerts set status=2,retries=5 where eventid=$1 returning alertid", r)
	post := retryEndpoint(t, f)
	cutoff := time.Now().Unix() + 10
	f.check(f.CleanupClosedProblems(ctx, cutoff))
	if code := post(auth.RoleAdmin, id); code != 409 {
		t.Fatal(code)
	}
	f.expect("select status=2 and retries=5 from alerts where alertid=$1", id)
	f.check(f.CleanupEvents(ctx, cutoff))
	if code := post(auth.RoleAdmin, id); code != 404 {
		t.Fatal(code)
	}
}
