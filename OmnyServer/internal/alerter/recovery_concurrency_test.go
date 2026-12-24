package alerter

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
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
	t.Run("older_first", func(t *testing.T) { testOverlappingSamples(t, false, false) })
	t.Run("during_confirmation", func(t *testing.T) { testOverlappingSamples(t, false, true) })
}

func TestAlertRecoveryNewestFinishesFirst(t *testing.T) {
	testOverlappingSamples(t, true, false)
}

func testOverlappingSamples(t *testing.T, newestFirst, pauseConfirmation bool) {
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
			config := f.historyTrigger()
			now := time.Now().Unix() - 1
			changed, confirm := make(chan struct{}), make(chan struct{})
			start := func(db *store.Postgres, ns int, value int, before bool) *historyBarrier {
				f.sampleJob(now, ns, value)
				barrier := &historyBarrier{Store: db, before: before, reached: make(chan struct{}), release: make(chan struct{})}
				engine := trigger.NewEngine(barrier, config, zerolog.Nop())
				if pauseConfirmation && !before {
					// Let the newer worker see the transition before the older one confirms it.
					engine.SetBroadcast(func(channel string, _ any) {
						if channel == "problems" {
							close(changed)
							select {
							case <-confirm:
							case <-ctx.Done():
							}
						}
					})
				}
				workers.Go(func() { db.RunIngestJobs(ctx, engine.ProcessItem, zerolog.Nop()) })
				select {
				case <-barrier.reached:
				case <-ctx.Done():
					t.Fatal("history not reached")
				}
				return barrier
			}
			a := start(f.Postgres, 1, first, false)
			b := start(f.peer(), 2, 1-first, true)
			if newestFirst {
				close(b.release)
				f.waitFor(ctx, "select count(*) from ingest_jobs", 1)
				close(a.release)
			} else if !pauseConfirmation {
				close(a.release)
				f.waitFor(ctx, "select count(*) from ingest_jobs", 1)
				close(b.release)
			} else {
				close(a.release)
				select {
				case <-changed:
				case <-ctx.Done():
					t.Fatal("transition not reached")
				}
				close(b.release)
				f.waitFor(ctx, "select count(*) from ingest_jobs", 1)
				if b.reads.Load() != 3 {
					t.Fatalf("expected evaluation, fresh read and confirmation, got %d", b.reads.Load())
				}
				close(confirm)
			}
			f.waitFor(ctx, "select count(*) from ingest_jobs", 0)
			if a.reads.Load() < 2 {
				t.Fatal("transition was not confirmed")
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
		for _, mode := range []string{"binding", "user", "before_plan", "direct"} {
			t.Run(channel+"/"+mode, func(t *testing.T) {
				f := recoveryFixture(t)
				f.sql("update media_types set type=$1", channel)
				if mode == "direct" {
					f.sql("delete from action_operations where op_type='recovery'")
					f.sql("insert into action_operations(actionid,op_type,mediatypeid) select $1,'recovery',mediatypeid from media_types where name='local'", f.action)
				}
				for cycle := 1; cycle <= 2; cycle++ {
					o := f.open(f.tr)
					f.next(false)
					r := f.recoverOpening(o)
					if cycle == 1 && mode == "before_plan" {
						f.sql("delete from users where username='receiver'")
					}
					f.next(false)
					if cycle == 1 {
						switch mode {
						case "binding":
							f.sql("delete from user_media")
						case "user":
							f.expect("select userid is not null and recipient_required from alerts where eventid=$1", r)
							f.sql("delete from users where username='receiver'")
						}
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
						f.expect("select count(*)=0 from alert_deliveries h join alerts a using(alertid) where a.eventid=$1 and h.status=1", r)
					}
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

func TestAlertRecoverySavedRecipient(t *testing.T) {
	for _, stage := range []string{"before_plan", "after_plan"} {
		t.Run(stage, func(t *testing.T) {
			f := recoveryFixture(t)
			ctx := t.Context()
			f.sql("insert into action_operations(actionid,op_type,mediatypeid,message) select $1,'recovery',mediatypeid,'direct' from media_types", f.action)
			o := f.open(f.tr)
			f.next(false)
			r := f.recoverOpening(o)
			if stage == "before_plan" {
				f.sql("delete from users where username='receiver'")
			}
			j, err := f.ClaimAlertJob(ctx)
			f.check(err)
			keys, err := f.PlanAlertJob(ctx, j, alerting.PlanRecovery)
			f.check(err)
			if len(keys) != 2 {
				t.Fatal(keys)
			}
			f.expect("select count(*)=2 and count(*) filter(where recipient_required)=1 from alert_event_operations where eventid=$1", r)
			f.sql("delete from users where username='receiver';delete from action_operations; update alert_event_jobs set lease_until=now() where finished_at is null")
			f.Close()
			peer := f.peer()
			ok, err := alerting.ProcessNext(ctx, peer, zerolog.Nop())
			f.check(err)
			if !ok {
				t.Fatal("lost plan")
			}
			a := New(peer, zerolog.Nop())
			var sent []notification.Message
			a.sender = senderFactory(sendFunc(func(m notification.Message) error { sent = append(sent, m); return nil }))
			a.processPending(ctx)
			if len(sent) != 1 || sent[0].Body != "direct" || sent[0].To != "" {
				t.Fatal("wrong delivery")
			}
			f.expect("select count(*)=1 from alerts where eventid=$1 and recipient_required and userid is null and status=2 and last_error='missing_recipient'", r)
			f.expect("select count(*)=1 from alerts where eventid=$1 and not recipient_required and status=1", r)
			f.expect("select outcome='queued' and attempt=2 from alert_event_jobs where eventid=$1", r)
		})
	}
}

func (f *fixture) historyTrigger() *cache.Config {
	f.sql("update triggers set expression='{h:k.last()}>0'")
	config := cache.New()
	f.check(config.Reload(f.Context(), f.Postgres))
	return config
}

func (f *fixture) sampleJob(clock int64, ns, value int) uint64 {
	return f.number(`WITH written AS (
 INSERT INTO history(itemid,clock,ns,value) VALUES($1,$2,$3,$4) RETURNING itemid)
 INSERT INTO ingest_jobs(itemid) SELECT itemid FROM written RETURNING job_id`, f.item, clock, ns, value)
}

func TestAlertRecoveryOneInterval(t *testing.T) {
	for _, order := range []string{"first_worker", "second_worker"} {
		t.Run(order, func(t *testing.T) {
			f := recoveryFixture(t)
			config := f.historyTrigger()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			var workers sync.WaitGroup
			defer func() { cancel(); workers.Wait() }()
			clock := time.Now().Unix() - 1
			f.sampleJob(clock, 1, 1)
			f.sampleJob(clock, 2, 1)
			start := func(db *store.Postgres) *historyBarrier {
				b := &historyBarrier{Store: db, reached: make(chan struct{}), release: make(chan struct{})}
				engine := trigger.NewEngine(b, config, zerolog.Nop())
				workers.Go(func() { db.RunIngestJobs(ctx, engine.ProcessItem, zerolog.Nop()) })
				select {
				case <-b.reached:
				case <-ctx.Done():
					t.Fatal("history read timeout")
				}
				return b
			}
			a, b := start(f.Postgres), start(f.peer())
			if order == "second_worker" {
				a, b = b, a
			}
			last := f.sampleJob(clock, 3, 0)
			// Both workers are stopped after the positive read. Publish the
			// new value now, but hold its own evaluation until both finish.
			f.sql("update ingest_jobs set available_at=now()+interval '1 hour' where job_id=$1", last)
			close(a.release)
			f.waitFor(ctx, "select count(*) from ingest_jobs", 2)
			f.expect("select count(*)=2 from events")
			close(b.release)
			f.waitFor(ctx, "select count(*) from ingest_jobs", 1)
			cancel()
			workers.Wait()
			if b.reads.Load() < 2 {
				t.Fatal("stale worker did not read fresh history")
			}
			f.expect("select count(*)=2 from events")
			f.expect("select count(*)=1 and bool_and(r_eventid is not null) from problem")
			f.sql("update ingest_jobs set available_at=now() where job_id=$1", last)
			f.ingest(trigger.NewEngine(f.Postgres, config, zerolog.Nop()))
			f.checkCycles(1)
		})
	}
}

func TestAlertRecoveryDistinctIntervals(t *testing.T) {
	f := recoveryFixture(t)
	engine := trigger.NewEngine(f.Postgres, f.historyTrigger(), zerolog.Nop())
	clock := time.Now().Unix() - 1
	for i, v := range []int{1, 0, 1, 0} {
		f.sampleJob(clock, i+1, v)
		f.ingest(engine)
		f.check(engine.ProcessItem(t.Context(), f.item))
	}
	f.checkCycles(2)
}

func (f *fixture) checkCycles(n int) {
	f.Helper()
	f.expect("select count(*)=0 from ingest_jobs")
	f.expect("select count(*)=$1 and count(distinct r_eventid)=$1 from problem", n)
	f.expect("select count(*) filter(where value=1)=$1 and count(*) filter(where value=0)=$1 from events", n)
	f.expect("select opening_version=$1 from triggers", n)
	for range 2 * n {
		f.next(false)
	}
	f.expect("select count(*)=0 from alert_event_jobs where finished_at is null")
	messages := f.receive()
	if len(messages) != n {
		f.Fatalf("got %d deliveries, want %d", len(messages), n)
	}
	f.expect("select count(*)=$1 and count(distinct idempotency_key)=$1 from alerts where status=1 and dedupe_key like 'recovery:v2:%'", n)
}
