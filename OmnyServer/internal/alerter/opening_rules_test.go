package alerter

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/model"
)

func (f *fixture) checkTwoOpenings() {
	for _, tr := range []uint64{f.tr, f.another()} {
		id := f.open(tr)
		_, err := alerting.ProcessNext(f.Context(), f.Postgres, zerolog.Nop())
		if err != nil || f.number("select count(*) from alerts where eventid=$1", id) != 1 {
			f.Errorf("event %d: %v, missing alert", id, err)
		}
	}
}

func TestAlertEventExpiredInvalidSuppression(t *testing.T) {
	f := setup(t)
	bad := model.EventSuppression{Name: "bad", ActiveUntil: 1, Conditions: map[string]any{"severity_min": "4"}}
	if _, err := f.CreateEventSuppression(t.Context(), bad); err == nil {
		t.Error("accepted invalid condition")
	}
	id := f.number(`insert into event_suppressions(name,active_until,conditions) values('legacy',1,'{"severity_min":"4"}') returning suppressionid`)
	f.checkTwoOpenings()
	bad.SuppressionID = id
	if err := f.UpdateEventSuppression(t.Context(), bad); err == nil {
		t.Error("accepted invalid update")
	}
	f.sql("update event_suppressions set active_until=0,trigger_id=99999")
	f.open(f.another())
	f.next(false)
	f.sql("update event_suppressions set trigger_id=null")
	event := f.open(f.another())
	f.next(true)
	f.expect("select last_error=$1 from alert_event_jobs where eventid=$2", fmt.Sprintf("invalid_suppression:%d", id), event)
	f.sql(`update event_suppressions set conditions='{"severity_min":0}'`)
	f.retry()
	f.expect("select outcome='suppressed' from alert_event_jobs where eventid=$1", event)
}

func TestAlertEventCorrelationUpdateDefaults(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	c, err := f.CreateEventCorrelation(ctx, model.EventCorrelation{Name: "initial"})
	f.check(err)
	f.check(f.UpdateEventCorrelation(ctx, model.EventCorrelation{CorrelationID: c.CorrelationID, Name: "renamed"}))
	got, err := f.GetEventCorrelation(ctx, c.CorrelationID)
	f.check(err)
	if got.Action != "link" || got.GroupBy != "tag" {
		t.Errorf("defaults %q %q", got.Action, got.GroupBy)
	}
	f.sql("update event_correlations set action='',group_by=''")
	f.checkTwoOpenings()
	c.Action = "invalid"
	if err = f.UpdateEventCorrelation(ctx, c); err == nil {
		t.Error("invalid update")
	}
	c.Name = "other"
	if _, err = f.CreateEventCorrelation(ctx, c); err == nil {
		t.Error("invalid create")
	}
	f.sql("update event_correlations set group_by='tag',group_key='missing',action='invalid'")
	f.open(f.another())
	f.next(false)
	f.sql("update event_correlations set group_by='trigger'")
	id := f.open(f.another())
	f.next(true)
	f.expect("select last_error=$1 from alert_event_jobs where eventid=$2", fmt.Sprintf("invalid_correlation:%d", c.CorrelationID), id)
}

func TestAlertEventTriggerRemovedBeforePlan(t *testing.T) {
	for _, kind := range []string{"direct", "cascade"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t)
			f.open(f.tr)
			if kind == "direct" {
				f.check(f.DeleteTrigger(t.Context(), f.tr))
			} else {
				f.sql("insert into templates(name) values('template');update triggers set templateid=(select templateid from templates);delete from templates")
			}
			for i := range 3 {
				f.sql("update alert_event_jobs set available_at=now()")
				claimed, err := alerting.ProcessNext(t.Context(), f.Postgres, zerolog.Nop())
				f.check(err)
				if claimed != (i == 0) {
					t.Fatal("unexpected claim", i)
				}
			}
			t.Log("attempts", f.number("select attempt from alert_event_jobs"))
			f.expect("select attempt=1 and outcome='trigger_removed' and finished_at is not null from alert_event_jobs")
			f.expect("select count(*)=0 from alerts")
		})
	}
}

func TestAlertEventWorkDeadlinePersistsRetry(t *testing.T) {
	f := setup(t)
	f.open(f.tr)
	f.sql("begin;select from problem for update")
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	ok, err := alerting.ProcessNext(ctx, f.Postgres, zerolog.Nop())
	f.sql("rollback")
	if !ok || err == nil || ctx.Err() != nil {
		t.Fatal(ok, err, ctx.Err())
	}
	var reason string
	var delay float64
	var released bool
	f.check(f.db.QueryRow(t.Context(), "select last_error,extract(epoch from available_at-now())::float8,lease_until is null from alert_event_jobs").Scan(&reason, &delay, &released))
	t.Logf("reason=%s delay=%f released=%v", reason, delay, released)
	if reason != "planning_timeout" || delay <= 0 || !released {
		t.Fatal("retry not scheduled", err)
	}
	f.retry()
}
