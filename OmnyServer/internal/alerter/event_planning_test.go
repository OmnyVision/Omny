package alerter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

func (f *fixture) another() uint64 {
	tr := f.number("insert into triggers(description,expression) values('second','1>0') returning triggerid")
	f.sql("insert into functions(triggerid,itemid,name) values($1,$2,'last')", tr, f.item)
	return tr
}

func TestAlertEventConcurrentGroups(t *testing.T) {
	for _, mode := range []string{"link", "suppress"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			f.sql("insert into event_correlations(name,group_by,action) values('c','host',$1)", mode)
			f.open(f.tr)
			f.open(f.another())
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var wg sync.WaitGroup
			ready := make(chan struct{}, 2)
			start := make(chan struct{})
			for range 2 {
				job, err := f.ClaimAlertJob(ctx)
				f.check(err)
				wg.Go(func() {
					_, err := f.PlanAlertJob(ctx, job, func(ctx context.Context, q store.AlertQueries, p model.Problem) (store.AlertPlan, error) {
						ready <- struct{}{}
						select {
						case <-start:
						case <-ctx.Done():
							return store.AlertPlan{}, ctx.Err()
						}
						return alerting.PlanOpening(ctx, q, p)
					})
					if err != nil {
						t.Log("concurrent planning", err)
					}
				})
			}
			for range 2 {
				select {
				case <-ready:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			close(start)
			wg.Wait()
			f.sql("update alert_event_jobs set lease_until=now() where finished_at is null")
			for range 2 {
				ok, err := alerting.ProcessNext(ctx, f.Postgres, zerolog.Nop())
				f.check(err)
				if !ok {
					break
				}
			}
			f.expect("select count(*)=1 from alerts join correlation_state on root_eventid=eventid")
			f.expect("select count(*)=1 from alerts")
			outcome, links := "linked", 1
			if mode == "suppress" {
				outcome, links = "correlated", 0
			}
			f.expect("select count(*)=1 from alert_event_jobs where outcome=$1", outcome)
			f.expect("select count(*)=$1 from event_correlation_links", links)
			root := f.number("select objectid from problem join correlation_state on root_eventid=eventid")
			f.check(f.CloseProblem(ctx, root, 100))
			f.next(false) // Process the separate recovery job.
			id := f.open(root)
			f.next(false)
			f.expect("select root_eventid=$1 from correlation_state", id)
		})
	}
}

func TestAlertEventPlanningFailures(t *testing.T) {
	f := setup(t)
	f.sql("insert into event_correlations(name,group_by) values('c','host')")
	f.open(f.tr)
	for _, tc := range []struct{ table, stage string }{
		{"functions", "host"}, {"triggers", "tags"}, {"event_correlations", "correlation"}, {"correlation_state", "correlation"},
		{"maintenance_windows", "maintenance"}, {"event_suppressions", "suppression"}, {"actions", "actions"}, {"action_conditions", "conditions"}, {"action_operations", "operations"},
	} {

		f.sql("alter table " + tc.table + " rename to unavailable;create table " + tc.table + "(invalid int)")
		f.next(true)
		f.expect("select last_error=$1 and not planned and lease_until is null from alert_event_jobs", tc.stage)
		f.sql("drop table " + tc.table + ";alter table unavailable rename to " + tc.table)
		f.expect("select count(*)=0 from correlation_state")
		f.sql("update alert_event_jobs set available_at=now()")
	}
	f.sql("insert into timeperiods(name,config) values('invalid','{}')")
	f.sql("insert into maintenance_windows(name,timeperiodid) select 'w',timeperiodid from timeperiods")
	f.next(true)
	f.expect("select last_error='invalid_period' from alert_event_jobs")
	f.sql("update alert_event_jobs set available_at=now();alter table timeperiods rename to unavailable;create table timeperiods(invalid int)")
	f.next(true)
	f.expect("select last_error='timeperiod' from alert_event_jobs")
	f.sql("drop table timeperiods;alter table unavailable rename to timeperiods;delete from maintenance_windows;update alert_event_jobs set available_at=now()")
	f.inject("correlation_state", "true")
	f.next(true)
	f.expect("select count(*)=0 from alerts")
	f.sql("drop trigger fail on correlation_state")
	f.retry()
	f.open(f.another())
	f.inject("event_correlation_links", "true")
	f.next(true)
	f.expect("select count(*)=1 from alerts")
	f.sql("drop trigger fail on event_correlation_links")
	f.retry()
	f.expect("select count(*)=1 from event_correlation_links")
}

func TestAlertEventDecisions(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct{ sql, outcome string }{
		{"update actions set status=1", "no_actions"},
		{"update actions set status=0;insert into action_conditions(actionid,value) select actionid,'4' from actions", "no_actions"},
		{"delete from action_conditions;update action_operations set op_type='recovery'", "no_operations"},
		{"insert into maintenance_windows(name,active_since,active_till) values('m',100,100)", "maintenance"},
		{"delete from maintenance_windows;insert into event_suppressions(name,active_until) values('s',100)", "suppressed"},
		{"update event_suppressions set active_until=99;insert into escalations(name) values('e');update actions set escalation_id=(select escalationid from escalations)", "queued"},
		{"delete from actions", "no_actions"},
	} {

		f.sql(tc.sql)
		p, err := f.createProblem(t.Context(), model.Problem{ObjectID: f.tr, Clock: 100})
		f.check(err)
		f.next(false)
		f.expect("select outcome=$1 and attempt=1 from alert_event_jobs where eventid=$2", tc.outcome, p.EventID)
		if tc.outcome == "queued" {
			f.expect("select count(*)=1 and count(escalation_id)=1 from alerts")
		}
		f.check(f.CloseProblem(t.Context(), f.tr, 101))
		f.next(false) // Process the separate recovery job.
	}

}

func TestAlertEventCleanup(t *testing.T) {
	f := setup(t)
	id := f.open(f.tr)
	f.inject("alerts", "true")
	f.next(true)
	f.sql("update alert_event_jobs set created_at=now()-interval '200 days'")
	clean := func() {
		f.check(f.CleanupEvents(t.Context(), time.Now().Unix()+100))
		f.check(f.CleanupClosedProblems(t.Context(), time.Now().Unix()+100))
	}
	clean()
	f.expect("select count(*)=1 from events join alert_event_jobs using(eventid)")
	f.sql("drop trigger fail on alerts")
	f.retry()
	f.check(f.CloseProblem(t.Context(), f.tr, 1))
	f.next(false) // Process the separate recovery job.
	f.expect("select status=3 from alerts")
	// An upgraded installation may still have pending alerts for a closed event.
	f.sql("update alerts set status=0;update alert_event_jobs set finished_at=now()-interval '31 days'")
	clean()
	f.expect("select count(*)=0 from alert_event_jobs")
	f.expect("select count(*)=1 from alerts")
	d, err := f.ClaimDelivery(t.Context(), time.Minute)
	f.check(err)
	if d.EventID != id || !errors.Is(f.CheckDelivery(t.Context(), d), store.ErrOpeningClosed) {
		t.Fatal("closed event allowed")
	}
	clean()
	f.expect("select count(*)=0 from events")
}

func TestAlertEventBoundaries(t *testing.T) {
	ctx := t.Context()
	if dsn := os.Getenv("OMNY_BOUNDARY_SCHEMA"); dsn != "" {
		n, err := strconv.Atoi(os.Getenv("OMNY_BOUNDARY"))
		if err != nil {
			t.Fatal(err)
		}
		db, err := store.NewPostgres(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		j, err := db.ClaimAlertJob(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			keys, err := db.PlanAlertJob(ctx, j, alerting.PlanOpening)
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range keys[:n-1] {
				if _, err = db.EnqueueAlert(ctx, j, key); err != nil {
					t.Fatal(err)
				}
			}
		}
		os.Exit(46)
	}
	f := setup(t)
	f.extra()
	for n := 0; n <= 3; n++ {
		id := f.open(f.tr)
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(c, os.Args[0], "-test.run=^TestAlertEventBoundaries$")
		cmd.Env = append(os.Environ(), "OMNY_BOUNDARY_SCHEMA="+f.dsn, fmt.Sprintf("OMNY_BOUNDARY=%d", n))
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 46 {
			t.Fatalf("%v %s", err, out)
		}
		f.expect("select count(*)=$1 from alerts where eventid=$2", max(0, n-1), id)
		f.sql("update alert_event_jobs set lease_until=now() where eventid=$1", id)
		other, err := store.NewPostgres(ctx, f.dsn)
		f.check(err)
		ok, err := alerting.ProcessNext(ctx, other, zerolog.Nop())
		other.Close()
		f.check(err)
		if !ok {
			t.Fatal("not resumed")
		}
		for _, key := range []string{fmt.Sprint(f.op), fmt.Sprint(f.op + 1), "esc:1"} {
			f.expect("select count(*)=1 from alerts where dedupe_key=$1", fmt.Sprintf("%d:%d:%s", id, f.action, key))
		}
		f.check(f.CloseProblem(ctx, f.tr, 200))
		f.next(false) // Process the separate recovery job.
	}
}

func TestAlertEventCancellation(t *testing.T) {
	f := setup(t)
	id := f.open(f.tr)
	f.sql("begin;select from problem for update")
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	ok, err := alerting.ProcessNext(ctx, f.Postgres, zerolog.Nop())
	if !ok || err == nil || ctx.Err() == nil {
		t.Fatal(ok, err)
	}
	f.sql("rollback")
	f.expect("select lease_until>now() and last_error='' from alert_event_jobs")
	f.sql("update alert_event_jobs set attempt=1000000,lease_until=now()")
	f.inject("alerts", fmt.Sprintf("new.eventid=%d", id))
	f.open(f.another())
	f.next(true)
	f.expect("select available_at between now()+interval '250 seconds' and now()+interval '258 seconds' from alert_event_jobs where eventid=$1", id)
	f.next(false)
	f.expect("select count(*)=1 from alerts where eventid<>$1", id)
	f.sql("drop trigger fail on alerts")
	f.retry()
}

func TestAlertEventMissingHost(t *testing.T) {
	f := setup(t)
	f.sql("update items set hostid=null")
	f.open(f.tr)
	f.next(false)
	f.expect("select count(*)=1 from alerts")
}

func TestAlertEventCloseBeforeInsert(t *testing.T) {
	f := setup(t)
	id := f.open(f.tr)
	ctx := t.Context()
	j, err := f.ClaimAlertJob(ctx)
	f.check(err)
	keys, err := f.PlanAlertJob(ctx, j, alerting.PlanOpening)
	f.check(err)
	f.check(f.CloseProblem(ctx, f.tr, time.Now().Unix()))
	f.next(false) // Process the separate recovery job.
	b := f.open(f.tr)
	done, err := f.EnqueueAlert(ctx, j, keys[0])
	f.check(err)
	if !done {
		t.Fatal("closed event not terminal")
	}
	f.next(false)
	f.expect("select outcome='closed' from alert_event_jobs where eventid=$1", id)
	f.expect("select count(*)=1 and min(eventid)=$1 from alerts", b)
	f.sql("update alerts set status=1")
	f.check(f.CloseProblem(ctx, f.tr, time.Now().Unix()))
	f.next(false) // Process the separate recovery job.
	if _, err := f.ClaimDelivery(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("sent event still active", err)
	}
	f.expect("select status=1 from alerts")
}

func TestAlertEventCleanupDuringRetry(t *testing.T) {
	f := setup(t)
	f.open(f.tr)
	f.inject("alerts", "true")
	f.next(true)
	f.sql("drop trigger fail on alerts;update alert_event_jobs set available_at=now()")
	ctx := t.Context()
	j, err := f.ClaimAlertJob(ctx)
	f.check(err)
	keys, err := f.PlanAlertJob(ctx, j, alerting.PlanOpening)
	f.check(err)
	start := make(chan struct{})
	cleaned := make(chan error, 1)
	go func() { <-start; cleaned <- f.CleanupEvents(ctx, time.Now().Unix()+100) }()
	close(start)
	_, err = f.EnqueueAlert(ctx, j, keys[0])
	f.check(<-cleaned)
	f.check(err)
	f.expect("select count(*)=1 from events join alerts using(eventid)")
}
