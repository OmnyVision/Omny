package alerter

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
)

func TestAlertEventUnrelatedInvalidAction(t *testing.T) {
	for _, order := range []string{"name-first", "severity-first"} {
		t.Run(order, func(t *testing.T) {
			f := setup(t)
			other := f.number("insert into actions(name) values('other') returning actionid")
			conds := []model.ActionCondition{
				{ActionID: other, ConditionType: alerting.CondName, Operator: alerting.OpEqual, Value: "different"},
				{ActionID: other, ConditionType: alerting.CondSeverity, Operator: alerting.OpEqual, Value: "bad"},
			}
			if order == "severity-first" {
				slices.Reverse(conds)
			}
			for _, c := range conds {
				_, err := f.AddActionCondition(t.Context(), c)
				f.check(err)
			}
			_, err := f.AddActionOperation(t.Context(), model.ActionOperation{ActionID: other, OpType: "notify"})
			f.check(err)
			f.open(f.tr)
			f.open(f.another())
			f.next(false)
			f.next(false)
			f.expect("select count(distinct eventid)=2 and count(*)=2 from alerts where actionid=$1", f.action)
			f.expect("select count(*)=0 from alerts where actionid=$1", other)
			f.sql("update action_conditions set value='opening' where actionid=$1 and conditiontype=$2", other, alerting.CondName)
			id := f.open(f.another())
			f.next(true)
			f.expect("select last_error=$2 and not planned and available_at>now() from alert_event_jobs where eventid=$1", id, fmt.Sprintf("invalid_condition:%d", other))
			f.expect("select count(*)=0 from alerts where eventid=$1", id)
			f.sql("update action_conditions set value='0' where actionid=$1 and conditiontype=$2", other, alerting.CondSeverity)
			f.retry()
			f.expect("select count(*)=2 and count(distinct actionid)=2 from alerts where eventid=$1", id)
		})
	}
}

func TestAlertEventPartialStepNextDue(t *testing.T) {
	for _, state := range []string{"open", "closed", "first-confirm", "first-confirm-closed", "step-deleted", "legacy"} {
		t.Run(state, func(t *testing.T) {
			f := setup(t)
			f.step()
			f.sql(`insert into escalation_steps(escalationid,step,mediatypeid,delay_seconds,send_to)
  select escalationid,2,mediatypeid,30,'["C"]'::jsonb from escalation_steps where step=1`)
			var calls, ids []string
			factory := func(model.MediaType) (notification.Sender, error) {
				return sendFunc(func(m notification.Message) error {
					calls = append(calls, m.To)
					ids = append(ids, m.ID)
					return nil
				}), nil
			}
			ctx := t.Context()
			alert, err := f.GetAlert(ctx, f.number("select alertid from alerts"))
			f.check(err)
			d := New(&checkFailure{Store: f.Postgres}, zerolog.Nop())
			lost := state == "first-confirm" || state == "first-confirm-closed" || state == "step-deleted"
			if lost {
				f.inject("escalation_recipient_progress", "true")
				d = New(f.Postgres, zerolog.Nop())
			}
			d.sender = factory
			d.engine.SetClock(func() time.Time { return alert.CreatedAt })
			d.processPending(ctx)
			if len(calls) != 1 || calls[0] != "A" {
				t.Fatal(calls)
			}
			f.expect("select active_step_id=(select stepid from escalation_steps where step=1) from alerts")
			if lost {
				f.sql("drop trigger fail on escalation_recipient_progress")
				f.expect("select count(*)=0 from escalation_recipient_progress")
			} else {
				f.expect("select count(*)=1 from escalation_recipient_progress")
			}
			switch state {
			case "legacy":
				f.sql("update alerts set active_step_id=null")
			case "step-deleted":
				f.sql("delete from escalation_steps where step=1")
			}
			closed := state == "closed" || state == "first-confirm-closed"
			f.expect("select count(*)=0 from alert_deliveries")
			if closed {
				f.check(f.CloseProblem(ctx, f.tr, time.Now().Unix()))
			}
			d = New(f.Postgres, zerolog.Nop())
			d.sender = factory
			d.engine.SetClock(func() time.Time { return alert.CreatedAt.Add(61 * time.Second) })
			f.sql("update alerts set delivery_lease_until=now() where status=0")
			for range 3 {
				f.sql("update alerts set next_attempt_at=0")
				d.processPending(ctx)
			}
			f.expect("select active_step_id is null from alerts")
			if state == "step-deleted" {
				if !slices.Equal(calls, []string{"A", "C"}) {
					t.Fatal(calls)
				}
				f.expect("select count(*)=1 and min(escalation_step)=2 from alert_deliveries where status=1")
				return
			}
			if closed {
				if !slices.Equal(calls, []string{"A"}) {
					t.Fatal(calls)
				}
				f.expect("select status=3 from alerts")
				f.expect("select count(*)=0 from alert_deliveries")
				return
			}
			want := []string{"A", "B", "C"}
			if lost {
				want = []string{"A", "A", "B", "C"}
				if len(ids) < 2 || ids[0] == "" || ids[0] != ids[1] {
					t.Fatal("unstable retry key")
				}
			}
			if !slices.Equal(calls, want) {
				t.Fatal(calls)
			}
			f.expect("select count(*)=2 and count(distinct escalation_step)=2 from alert_deliveries where status=1")
			f.sql("update alert_deliveries set sent_at=sent_at-3600;update alerts set next_attempt_at=0")
			d.processPending(ctx)
			if !slices.Equal(calls, append(want, "C")) {
				t.Fatal(calls)
			}
		})
	}
}
