package alerter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

// Restrict fault injection to the fixture's private schema.
func (f *fixture) withoutHosts(run func()) {
	f.replaceHosts("invalid int", run)
}

func (f *fixture) replaceHosts(columns string, run func()) {
	f.Helper()
	f.expect("select current_schema() like 'opening_%' and to_regclass('public.hosts') is null")
	f.sql("alter table hosts rename to saved_hosts;create table hosts(" + columns + ")")
	defer f.sql("drop table hosts;alter table saved_hosts rename to hosts")
	run()
}

func (f *fixture) processOn(db *store.Postgres) {
	f.Helper()
	ok, err := alerting.ProcessNext(f.Context(), db, zerolog.Nop())
	if !ok || err != nil {
		f.Fatal(ok, err)
	}
}

func TestAlertHostRetry(t *testing.T) {
	for _, mode := range []string{"opening", "recovery", "snapshot", "plan", "broken_link"} {
		t.Run(mode, func(t *testing.T) {
			f := recoveryFixture(t)
			f.sql("update hosts set name='db-01';update action_operations set ack_problem=true,set_severity=5 where op_type='recovery';insert into event_correlations(name,group_by) values('c','host')")
			f.hostCondition(f.action, alerting.OpEqual, "db-01")
			mt := f.number("select mediatypeid from media_types")
			f.hostCondition(f.route("other", mt), alerting.OpNotEqual, "db-01")
			all := f.route("all", mt)
			o := f.open(f.tr)
			event, recoveryOf := o, uint64(0)
			if mode == "recovery" {
				event, recoveryOf = f.recoverOpening(o), o
				f.next(false)
				f.expect("select outcome='closed' from alert_event_jobs where eventid=$1", o)
			} else {
				f.sql(`insert into event_suppressions(name,conditions) values('s','{"host_contains":"web-"}')`)
			}
			var buf bytes.Buffer
			var before time.Time
			f.check(f.db.QueryRow(t.Context(), "SELECT clock_timestamp()").Scan(&before))
			reason := "host"
			fail := func() {
				ok, err := alerting.ProcessNext(t.Context(), f.Postgres, zerolog.New(&buf))
				if !ok || err == nil {
					t.Fatal(ok, err)
				}
			}
			switch mode {
			case "snapshot", "plan":
				table := "problem_hosts"
				if mode == "plan" {
					table = "alert_event_operations"
					reason = "planning"
				}
				f.inject(table, "true")
				fail()
				f.sql("drop trigger fail on " + table)
			case "broken_link":
				f.replaceHosts("hostid bigint,name text", fail)
			default:
				f.withoutHosts(fail)
			}
			var log struct {
				EventID         uint64
				Recovery        uint64 `json:"recovery_of"`
				Attempt         int
				Reason, Message string
				Delay           float64
				Scheduled       bool
			}
			f.check(json.Unmarshal(buf.Bytes(), &log))
			if log.EventID != event || log.Recovery != recoveryOf || log.Attempt != 1 || log.Message != "retry event notification" || log.Reason != reason || !log.Scheduled || log.Delay <= 0 {
				t.Fatal(log)
			}
			f.expect(`select last_error=$2 and attempt=1 and not planned
 and finished_at is null and lease_until is null
 and available_at >= $3::timestamptz + interval '1 second'
 from alert_event_jobs where eventid=$1`, event, reason, before)
			f.expect(`select not exists(select from alerts) and not exists(select from alert_event_operations)
 and not exists(select from correlation_state) and not exists(select from problem_hosts)
 and acknowledged=0 and severity=0 from problem where eventid=$1`, o)
			peer := f.peer()
			if mode == "opening" {
				ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
				done := make(chan struct{})
				go func() { defer close(done); alerting.Run(ctx, peer, zerolog.Nop()) }()
				defer func() { cancel(); <-done }()
				for f.number("select count(*) from alert_event_jobs where finished_at is not null") == 0 {
					select {
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-time.After(50 * time.Millisecond):
					}
				}
			} else {
				f.sql("update alert_event_jobs set available_at=now() where eventid=$1", event)
				f.processOn(peer)
			}
			f.expect("select attempt=2 and outcome='queued' and last_error='' and lease_until is null from alert_event_jobs where eventid=$1", event)
			f.expect("select count(*)=1 and min(host_name)='db-01' from problem_hosts")
			f.expectRoutes(event, event != o, f.action, all)
			if event != o {
				f.expect("select acknowledged=1 and severity=5 from problem where eventid=$1", o)
			}
		})
	}
}

func TestAlertHostRecoveryFallback(t *testing.T) {
	for _, mode := range []string{"no_condition", "no_operation", "removed", "unrelated", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			f := recoveryFixture(t)
			other := f.route("other", f.number("select mediatypeid from media_types"))
			if mode != "no_condition" {
				f.hostCondition(other, alerting.OpNotEqual, "other")
			}
			o := f.open(f.tr)
			r := f.recoverOpening(o)
			f.next(false)
			switch mode {
			case "no_operation":
				f.sql("delete from action_operations where actionid=$1 and op_type='recovery'", other)
			case "disabled":
				f.sql("update actions set status=1 where actionid=$1", other)
			case "unrelated":
				f.sql("insert into action_conditions(actionid,conditiontype,operator,value) values($1,1,0,'other')", other)
			case "removed":
				f.sql("delete from triggers")
			}
			if mode == "removed" {
				f.next(false)
				f.expect("select hostid is null from problem_hosts where eventid=$1", o)
			} else {
				f.withoutHosts(func() { f.next(false) })
				f.expect("select count(*)=0 from problem_hosts")
			}
			if mode == "no_condition" {
				f.expectRoutes(r, true, f.action, other)
			} else {
				f.expectRoutes(r, true, f.action)
			}
		})
	}
}

func TestAlertHostRetention(t *testing.T) {
	f := recoveryFixture(t)
	ctx := t.Context()
	f.hostCondition(f.action, alerting.OpEqual, "h")
	f.sql("insert into maintenance_windows(name,active_since,active_till) values ('pause',1,4102444800)")
	o := f.open(f.tr)
	f.next(false)
	f.expect("select outcome='maintenance' from alert_event_jobs where eventid=$1", o)
	f.sql("update hosts set name='other';delete from functions;update alert_event_jobs set finished_at=now()-interval '31 days'")
	cutoff := time.Now().Unix() + 100
	f.check(f.CleanupEvents(ctx, cutoff))
	f.check(f.CleanupClosedProblems(ctx, cutoff))
	f.expect("select not exists(select from events) and not exists(select from alert_event_jobs) and host_name='h' from problem_hosts")
	r := f.recoverOpening(o)
	f.sql("delete from triggers;delete from hosts")
	f.withoutHosts(func() { f.processOn(f.peer()) })
	f.expectRoutes(r, true, f.action)
	f.check(f.CleanupClosedProblems(ctx, cutoff))
	f.expect("select host_name='h' from problem_hosts where eventid=$1", o)
	if len(f.receive()) != 1 {
		t.Fatal("lost recovery")
	}
	f.check(f.CleanupClosedProblems(ctx, cutoff))
	f.expect("select not exists(select from problem_hosts) and not exists(select from problem)")
}

func TestAlertHostRecoveryFlags(t *testing.T) {
	f := recoveryFixture(t)
	f.hostCondition(f.action, alerting.OpNotEqual, "db-01")
	f.sql("update action_operations set mediatypeid=null,ack_problem=true,set_severity=5 where op_type='recovery'")
	ctx := t.Context()
	var jobs []store.AlertJob
	for _, name := range []string{"db-01", "web-01"} {
		f.sql("update hosts set name=$1", name)
		o := f.open(f.tr)
		f.next(false)
		r := f.recoverOpening(o)
		j, err := f.ClaimAlertJob(ctx)
		f.check(err)
		if j.EventID != r {
			t.Fatal(j)
		}
		jobs = append(jobs, j)
	}
	fresh := f.open(f.tr)
	for i := 1; i >= 0; i-- {
		keys, err := f.PlanAlertJob(ctx, jobs[i], alerting.PlanRecovery)
		f.check(err)
		if len(keys) != 0 {
			t.Fatal(keys)
		}
		f.expect("select acknowledged=$2 and severity=$3 from problem where eventid=$1", jobs[i].RecoveryOf, i, i*5)
		f.expect("select severity=0 and acknowledged=0 from events where eventid=$1", jobs[i].EventID)
	}
	f.expect("select severity=0 and acknowledged=0 and r_eventid is null from problem where eventid=$1", fresh)
}

func TestAlertHostResume(t *testing.T) {
	f := recoveryFixture(t)
	f.hostCondition(f.action, alerting.OpEqual, "h")
	f.sql("insert into action_operations(actionid,op_type,mediatypeid,userid,message) select $1,'recovery',mediatypeid,userid,'original' from user_media", f.action)
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	f.inject("alerts", "new.message='original'")
	f.next(true)
	f.expect("select count(*)=1 from alerts where eventid=$1", r)
	f.sql(`drop trigger fail on alerts;create table pending as select * from alert_event_operations;
 update action_conditions set value='other';update hosts set name='new';delete from action_operations;
 update alert_event_jobs set available_at=now() where finished_at is null`)
	ctx := t.Context()
	a, err := f.ClaimAlertJob(ctx)
	f.check(err)
	f.sql("update alert_event_jobs set lease_until=now() where eventid=$1", r)
	f.Close()
	peer := f.peer()
	f.withoutHosts(func() { f.processOn(peer) })
	if _, err = peer.PlanAlertJob(ctx, a, alerting.PlanRecovery); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	f.expect(`select count(*)=1 from pending p join alerts a using(eventid,dedupe_key,userid,mediatypeid,message,idempotency_key) where p.message='original'`)
	f.expect("select count(*)=2 and count(distinct idempotency_key)=2 from alerts where eventid=$1", r)
	if len(f.receive()) != 2 {
		t.Fatal("partial delivery")
	}
}

func TestAlertHostIngest(t *testing.T) {
	f := recoveryFixture(t)
	f.sql("update hosts set name='db-01',visible_name='web-01';update triggers set description='web-01',expression='{db-01:k.last()}>0';update action_operations set userid=(select userid from user_media)")
	f.hostCondition(f.action, alerting.OpEqual, "db-01")
	f.hostCondition(f.route("excluded", f.number("select mediatypeid from media_types")), alerting.OpNotEqual, "db-01")
	config := cache.New()
	f.check(config.Reload(t.Context(), f.Postgres))
	peer := f.peer()
	engine := trigger.NewEngine(f.Postgres, config, zerolog.Nop())
	clock := time.Now().Unix() - 1
	seen := map[string]bool{}
	for i, value := range []int{1, 0, 1, 0} {
		f.sampleJob(clock, i+1, value)
		f.ingest(engine)
		f.processOn(peer)
		id := f.number("select max(eventid) from events")
		f.expectRoutes(id, value == 0, f.action)
		var messages []notification.Message
		a := New(peer, zerolog.Nop())
		a.sender = senderFactory(sendFunc(func(m notification.Message) error { messages = append(messages, m); return nil }))
		a.processPending(t.Context())
		if len(messages) != 1 {
			t.Fatal(len(messages))
		}
		m := messages[0]
		if m.ID == "" || seen[m.ID] || m.To != "receiver@example.test" || m.Body != fmt.Sprint(id) {
			t.Fatal("wrong message", i)
		}
		seen[m.ID] = true
		f.expect("select count(*)=1 from alerts a join alert_deliveries h using(alertid) where a.eventid=$1 and a.idempotency_key=$2 and a.status=1 and h.status=1", id, m.ID)
	}
	f.expect("select count(*)=2 and count(distinct r_eventid)=2 from problem")
	f.expect("select count(*)=4 from alert_deliveries")
}

func TestAlertHostCancel(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	j, err := f.ClaimAlertJob(t.Context())
	f.check(err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = f.PlanAlertJob(ctx, j, func(ctx context.Context, q store.AlertQueries, pr model.Problem) (store.AlertPlan, error) {
		plan, err := alerting.PlanOpening(ctx, q, pr)
		f.check(err)
		cancel()
		return plan, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.expect("select not planned and not exists(select from problem_hosts) and not exists(select from alert_event_operations) from alert_event_jobs where eventid=$1", o)
	f.sql("update alert_event_jobs set lease_until=now() where eventid=$1", o)
	f.processOn(f.peer())
	f.expectRoutes(o, false, f.action)
}
