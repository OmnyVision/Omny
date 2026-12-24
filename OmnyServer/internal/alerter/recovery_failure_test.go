package alerter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

func TestAlertRecoveryRollback(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	f.next(false)
	d := f.claim()
	f.sql("update triggers set expression='1<0'")
	engine := trigger.NewEngine(f.Postgres, nil, zerolog.Nop())
	f.sql(`create function reject_write() returns trigger language plpgsql as $$
 begin raise exception 'test failure';end$$`)
	for table, operation := range map[string]string{"events": "insert", "problem": "update", "alerts": "update", "alert_event_jobs": "insert"} {
		stage := operation + " on " + table
		f.sql("create trigger reject before " + stage + " for each row execute function reject_write()")
		if err := engine.ProcessItem(t.Context(), f.item); err == nil {
			t.Fatal(stage)
		}
		f.expect("select r_eventid is null from problem where eventid=$1", o)
		f.expect("select count(*)=1 from events")
		f.expect("select count(*)=1 from alert_event_jobs")
		f.check(f.CheckDelivery(t.Context(), d))
		f.sql("drop trigger reject on " + table)
	}
	f.check(engine.ProcessItem(t.Context(), f.item))
	f.expect("select count(*)=1 from events where value=0")
	f.next(false)
	if len(f.receive()) != 1 {
		t.Fatal("missing recovery")
	}
}

type crashAfterRecovery struct{ store.Store }

func (c crashAfterRecovery) RecoverProblem(ctx context.Context, tr, o uint64, clock int64) (uint64, error) {
	r, err := c.Store.RecoverProblem(ctx, tr, o, clock)
	if r != 0 && err == nil {
		os.Exit(45)
	}
	return r, err
}

func TestAlertRecoveryCrash(t *testing.T) {
	if dsn := os.Getenv("IS45_CHILD_SCHEMA"); dsn != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		p, err := store.NewPostgres(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		switch os.Getenv("IS45_STAGE") {
		case "commit":
			p.RunIngestJobs(ctx, trigger.NewEngine(crashAfterRecovery{p}, nil, zerolog.Nop()).ProcessItem, zerolog.Nop())
		case "claim", "plan":
			j, err := p.ClaimAlertJob(ctx)
			if err != nil || j.RecoveryOf == 0 {
				t.Fatal(j, err)
			}
			if os.Getenv("IS45_STAGE") == "plan" {
				keys, err := p.PlanAlertJob(ctx, j, alerting.PlanRecovery)
				if err != nil || len(keys) != 1 {
					t.Fatal(keys, err)
				}
			}
			os.Exit(45)
		case "resume":
			ok, err := alerting.ProcessNext(ctx, p, zerolog.Nop())
			if !ok || err != nil {
				t.Fatal(ok, err)
			}
			a := New(p, zerolog.Nop())
			calls := 0
			a.sender = senderFactory(sendFunc(func(m notification.Message) error {
				if m.To != "receiver@example.test" || m.ID == "" {
					t.Fatal("wrong recipient")
				}
				calls++
				return nil
			}))
			a.processPending(ctx)
			if calls != 1 {
				t.Fatal(calls)
			}
			return
		}
		t.Fatal("barrier not reached")
	}
	for _, stage := range []string{"commit", "claim", "plan"} {
		t.Run(stage, func(t *testing.T) {
			f := recoveryFixture(t)
			o := f.open(f.tr)
			f.next(false)
			if stage == "commit" {
				f.sql("update triggers set expression='1<0'")
				f.sql("insert into ingest_jobs(itemid) values($1)", f.item)
			} else {
				f.recoverOpening(o)
			}
			child := func(mode string, code int) {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAlertRecoveryCrash$")
				cmd.Env = append(os.Environ(), "IS45_CHILD_SCHEMA="+f.dsn, "IS45_STAGE="+mode)
				out, err := cmd.CombinedOutput()
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
					t.Fatalf("%s %v %s", mode, err, out)
				}
				t.Log(mode, cmd.ProcessState.ExitCode())
			}
			child(stage, 45)
			f.expect("select count(*)=1 from alert_event_jobs where recovery_of=$1 and finished_at is null and planned=$2", o, stage == "plan")
			f.expect("select status=3 from alerts")
			if stage == "commit" {
				f.expect("select count(*)=1 from ingest_jobs")
				f.sql("update ingest_jobs set available_at=now()")
				f.ingest(trigger.NewEngine(f.peer(), nil, zerolog.Nop()))
			} else {
				f.expect("select lease_until>now() from alert_event_jobs where recovery_of=$1", o)
				f.sql("update alert_event_jobs set lease_until=now() where recovery_of=$1", o)
			}
			child("resume", 0)
			f.expect("select count(*)=1 from alerts a join alert_deliveries h using(alertid) join problem p on p.r_eventid=a.eventid where a.status=1 and h.status=1")
		})
	}
}

func TestAlertRecoveryRetryAfterRestart(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	f.inject("alerts", "true")
	f.next(true)
	f.expect("select planned and available_at>now() and last_error='enqueue' and lease_until is null from alert_event_jobs where eventid=$1", r)
	f.sql("drop trigger fail on alerts")
	p := f.peer()
	f.Postgres.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); alerting.Run(ctx, p, zerolog.Nop()) }()
	for f.number("select count(*) from alerts where eventid=$1", r) == 0 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	<-done
	f.expect("select attempt=2 and outcome='queued' from alert_event_jobs where eventid=$1", r)
	if len(f.receive()) != 1 {
		t.Fatal("delivery after restart")
	}
}

func TestAlertRecoveryPartialPlan(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	f.next(false)
	other := f.number("insert into actions(name) values('second') returning actionid")
	for _, id := range []uint64{f.action, other} {
		f.sql("insert into action_operations(actionid,op_type,mediatypeid,userid,message) select $1,'recovery',mediatypeid,userid,'original' from user_media", id)
	}
	r := f.recoverOpening(o)
	f.inject("alerts", fmt.Sprintf("new.dedupe_key='recovery:v2:%d:%d:%d'", r, f.action, f.op+2))
	f.next(true)
	f.expect("select count(*)=2 from alerts where eventid=$1", r)
	f.expect("select count(*)=1 and min(position)=1 from alert_event_operations")
	f.sql("drop trigger fail on alerts;update action_operations set message='changed',userid=null;update actions set status=1")
	f.retry()
	f.expect("select count(*)=3 and count(distinct idempotency_key)=3 and count(distinct actionid)=2 and count(escalation_id)=0 and bool_and(message<>'changed') from alerts where eventid=$1", r)
	if len(f.receive()) != 3 {
		t.Fatal("partial recovery")
	}
}

func TestAlertRecoveryConflict(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	f.inject("alerts", "true")
	f.next(true)
	f.sql(`drop trigger fail on alerts;
 insert into alerts(eventid,dedupe_key,actionid,userid,mediatypeid,subject,message,idempotency_key,status,retries)
 select eventid,dedupe_key,actionid,userid,mediatypeid,subject,'different','existing',2,5 from alert_event_operations`)
	f.sql("update alert_event_jobs set available_at=now()")
	f.next(true)
	f.expect("select last_error='enqueue_conflict' from alert_event_jobs where eventid=$1", r)
	f.sql("update alerts set message=(select message from alert_event_operations) where eventid=$1", r)
	f.retry()
	id := f.number("select alertid from alerts where eventid=$1 and status=2 and retries=5 and idempotency_key='existing'", r)
	post := retryEndpoint(t, f)
	if post("", id) != 401 || post(auth.RoleOperator, id) != 403 || post(auth.RoleAdmin, id+1) != 404 || post(auth.RoleAdmin, id) != 200 {
		t.Fatal("recovery retry access")
	}

	if ms := f.receive(); len(ms) != 1 || ms[0].ID != "existing" {
		t.Fatal(ms)
	}
	if post(auth.RoleAdmin, id) != 409 {
		t.Fatal("successful recovery was reset")
	}
}

func TestAlertRecoveryInvalidPair(t *testing.T) {
	f := recoveryFixture(t)
	ctx := t.Context()
	_, err := f.db.Exec(ctx, "insert into alerts(eventid,actionid) values(99999,$1)", f.action)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23503" {
		t.Fatal(err)
	}
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	f.sql("update events set objectid=objectid+1 where eventid=$1", r)
	f.next(true)
	f.expect("select last_error='planning_missing' and not planned from alert_event_jobs where eventid=$1", r)
	f.expect("select count(*)=0 from alerts where eventid=$1", r)
	f.sql("update events set objectid=objectid-1 where eventid=$1", r)
	f.retry()
}

func TestAlertRecoveryRetention(t *testing.T) {
	for _, order := range []string{"events", "problems", "parallel"} {
		t.Run(order, func(t *testing.T) {
			f := recoveryFixture(t)
			ctx := t.Context()
			o := f.open(f.tr)
			f.next(false)
			f.sql("update alerts set status=1")
			cutoff := time.Now().Unix() + 100
			f.check(f.CleanupEvents(ctx, cutoff))
			f.expect("select count(*)=0 from events")
			r := f.recoverOpening(o)
			peer := f.peer()
			clean := func() {
				switch order {
				case "events":
					f.check(f.CleanupEvents(ctx, cutoff))
					f.check(peer.CleanupClosedProblems(ctx, cutoff))
				case "problems":
					f.check(peer.CleanupClosedProblems(ctx, cutoff))
					f.check(f.CleanupEvents(ctx, cutoff))
				default:
					done := make(chan error, 1)
					go func() { done <- peer.CleanupClosedProblems(ctx, cutoff) }()
					f.check(f.CleanupEvents(ctx, cutoff))
					f.check(<-done)
				}
			}
			retained := func() {
				clean()
				f.expect("select count(*)=1 from problem p join events e on e.eventid=p.r_eventid where p.eventid=$1 and e.eventid=$2", o, r)
			}
			retained()
			f.sql("insert into action_operations(actionid,op_type,mediatypeid,userid) select $1,'recovery',mediatypeid,userid from user_media", f.action)
			j, err := f.ClaimAlertJob(ctx)
			f.check(err)
			keys, err := f.PlanAlertJob(ctx, j, alerting.PlanRecovery)
			f.check(err)
			retained()
			for _, key := range keys {
				_, err = f.EnqueueAlert(ctx, j, key)
				f.check(err)
				retained()
			}
			if len(f.receive()) != 2 {
				t.Fatal("lost recipient")
			}
			f.sql("update alert_event_jobs set finished_at=now()-interval '31 days'")
			clean()
			f.expect("select not exists(select from problem) and not exists(select from events) and not exists(select from alert_event_jobs)")
		})
	}
}

func TestAlertRecoveryRules(t *testing.T) {
	for _, mode := range []string{"disabled", "removed", "only-recovery", "flags", "invalid", "unrelated", "read-error", "maintenance"} {
		t.Run(mode, func(t *testing.T) {
			f := recoveryFixture(t)
			if mode == "only-recovery" {
				f.sql("delete from action_operations where op_type='notify'")
			}
			o := f.open(f.tr)
			r := f.recoverOpening(o)
			f.next(false)
			f.expect("select outcome='closed' from alert_event_jobs where eventid=$1", o)
			switch mode {
			case "disabled":
				f.sql("update actions set status=1")
			case "removed":
				f.sql("delete from triggers")
			case "flags":
				f.sql("update action_operations set mediatypeid=null,ack_problem=true,set_severity=5 where op_type='recovery'")
			case "invalid":
				f.sql("insert into action_conditions(actionid,value) values($1,'bad')", f.action)
				f.next(true)
				f.expect("select last_error like 'invalid_condition:%' from alert_event_jobs where eventid=$1", r)
				f.sql("delete from action_conditions;update alert_event_jobs set available_at=now()")
			case "unrelated":
				other := f.number("insert into actions(name) values('other') returning actionid")
				f.sql("insert into action_conditions(actionid,value) values($1,'bad')", other)
			case "read-error":
				f.sql("alter table action_operations rename to offline;create table action_operations(invalid int)")
				f.next(true)
				f.expect("select last_error='operations' from alert_event_jobs where eventid=$1", r)
				f.sql("drop table action_operations;alter table offline rename to action_operations;update alert_event_jobs set available_at=now()")
			case "maintenance":
				f.sql("insert into maintenance_windows(name,active_since,active_till) values('m',1,200);insert into event_suppressions(name,active_until) values('s',200)")
			}
			f.next(false)
			switch mode {
			case "disabled":
				f.expect("select outcome='no_actions' from alert_event_jobs where eventid=$1", r)
			case "flags":
				f.expect("select outcome='no_operations' from alert_event_jobs where eventid=$1", r)
				f.expect("select severity=5 and acknowledged=1 from problem")
			default:
				if len(f.receive()) != 1 {
					t.Fatal(mode)
				}
				return
			}
			f.expect("select count(*)=0 from alerts")
		})
	}
}

func TestAlertRecoveryWriteFailures(t *testing.T) {
	for _, mode := range []string{"outcome", "retry", "40001", "lost-before", "lost-after", "action", "media", "connection"} {
		t.Run(mode, func(t *testing.T) {
			f := recoveryFixture(t)
			ctx := t.Context()
			o := f.open(f.tr)
			f.next(false)
			r := f.recoverOpening(o)
			switch mode {
			case "outcome", "retry", "40001":
				condition := "new.outcome='queued'"
				if mode == "retry" {
					condition = "new.last_error<>''"
					f.inject("alerts", "true")
				}
				if mode == "40001" {
					condition = "new.planned and not old.planned"
				}
				f.sql(`create function fail_job() returns trigger language plpgsql as $$
 begin raise exception 'private fault' using errcode='40001'; end$$;
 create trigger reject before update on alert_event_jobs for each row when (` + condition + `) execute function fail_job()`)
				f.next(true)
				f.expect("select count(*)=0 from alerts where eventid=$1", r)
				if mode == "retry" {
					f.expect("select lease_until>now() and last_error='' from alert_event_jobs where eventid=$1", r)
					f.sql("drop trigger fail on alerts;update alert_event_jobs set lease_until=now() where finished_at is null")
				} else {
					f.expect("select last_error in ('enqueue_transaction_retry','planning_transaction_retry') and available_at>now() from alert_event_jobs where eventid=$1", r)
				}
				f.sql("drop trigger reject on alert_event_jobs")
			case "lost-before", "lost-after":
				_, err := alerting.ProcessNext(ctx, interrupted{f.Postgres, mode == "lost-after"}, zerolog.Nop())
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				if mode == "lost-after" {
					f.expect("select outcome='queued' from alert_event_jobs where eventid=$1", r)
					if len(f.receive()) != 1 {
						t.Fatal(mode)
					}
					return
				}
			case "action", "media", "connection":
				peer := f.peer()
				j, err := peer.ClaimAlertJob(ctx)
				f.check(err)
				keys, err := peer.PlanAlertJob(ctx, j, alerting.PlanRecovery)
				f.check(err)
				if mode == "connection" {
					peer.Close()
					if _, err = peer.EnqueueAlert(ctx, j, keys[0]); err == nil {
						t.Fatal("closed pool")
					}
				} else {
					if mode == "action" {
						f.sql("delete from actions")
					} else {
						f.sql("delete from media_types")
					}
				}
				f.sql("update alert_event_jobs set lease_until=now() where finished_at is null")
				if mode != "connection" {
					f.next(true)
					f.expect("select last_error='enqueue_foreign_key' and finished_at is null from alert_event_jobs where eventid=$1", r)
					f.expect("select count(*)=1 from alert_event_operations where eventid=$1", r)
					return
				}
			}
			f.retry()
			if len(f.receive()) != 1 {
				t.Fatal(mode)
			}
		})
	}
}

func TestAlertRecoveryExpiryUnderLock(t *testing.T) {
	f := recoveryFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	j, err := f.ClaimAlertJob(ctx)
	f.check(err)
	f.sql("update alert_event_jobs set lease_until=clock_timestamp()+interval '1 second' where eventid=$1", r)
	f.sql("begin;select from problem for update")
	done := make(chan error, 1)
	go func() { _, err := f.PlanAlertJob(ctx, j, alerting.PlanRecovery); done <- err }()
	for f.number("select count(*) from pg_stat_activity where pg_backend_pid()=any(pg_blocking_pids(pid))") == 0 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	f.sql("select pg_sleep(1);rollback")
	if err := <-done; !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	f.expect("select not planned and finished_at is null from alert_event_jobs where eventid=$1", r)
	f.expect("select count(*)=0 from alert_event_operations")
	f.next(false)
}

func TestAlertRecoveryMissingRecipient(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	f.next(false)
	f.recoverOpening(o)
	f.next(false)
	f.sql("delete from user_media;update media_types set type='smtp'")
	if len(f.receive()) != 0 {
		t.Fatal("unexpected fallback")
	}
	f.expect("select status=2 and last_error='missing_recipient' from alerts where eventid=(select r_eventid from problem)")
}
