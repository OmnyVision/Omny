package alerter

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

type checkFailure struct {
	store.Store
	calls int
}

func (s *checkFailure) CheckDelivery(ctx context.Context, d store.Delivery) error {
	s.calls++
	if s.calls == 3 {
		return context.DeadlineExceeded
	}
	return s.Store.CheckDelivery(ctx, d)
}

type sendFunc func(notification.Message) error

func (fn sendFunc) Send(_ context.Context, m notification.Message) error { return fn(m) }

func (f *fixture) step() {
	f.extra()
	mt := f.media()
	f.sql("delete from action_operations")
	f.sql(`insert into escalation_steps(escalationid,step,mediatypeid,send_to,severity) select escalation_id,1,$1,'["A","B"]',5 from actions`, mt)
	f.open(f.tr)
	f.next(false)
}

func TestAlertEventStepCheckFailureAfterFirstRecipient(t *testing.T) {
	f := setup(t)
	f.step()
	ctx := t.Context()
	var calls []string
	factory := func(model.MediaType) (notification.Sender, error) {
		return sendFunc(func(m notification.Message) error { calls = append(calls, m.To); return nil }), nil
	}
	d := New(&checkFailure{Store: f.Postgres}, zerolog.Nop())
	d.sender = factory
	d.processPending(ctx)
	if !slices.Equal(calls, []string{"A"}) {
		t.Fatal(calls)
	}
	f.expect("select count(*)=0 from alert_deliveries where status=1")
	d = New(f.Postgres, zerolog.Nop())
	d.sender = factory
	f.sql("update alerts set delivery_lease_until=now(),next_attempt_at=0")
	d.processPending(ctx)
	if !slices.Equal(calls, []string{"A", "B"}) {
		t.Fatal(calls)
	}
	f.sql("update alert_deliveries set sent_at=sent_at-3600;update alerts set next_attempt_at=0")
	d.processPending(ctx)
	if !slices.Equal(calls, []string{"A", "B", "A", "B"}) {
		t.Fatal(calls)
	}
}

func TestAlertEventStepClosed(t *testing.T) {
	for _, before := range []bool{false, true} {
		f := setup(t)
		f.step()
		ctx := t.Context()
		var calls []string
		closeProblem := func() { f.check(f.CloseProblem(ctx, f.tr, time.Now().Unix())) }
		d := New(f.Postgres, zerolog.Nop())
		d.sender = func(model.MediaType) (notification.Sender, error) {
			if before {
				closeProblem()
			}
			return sendFunc(func(m notification.Message) error { calls = append(calls, m.To); closeProblem(); return nil }), nil
		}
		d.processPending(ctx)
		f.expect("select status=3 from alerts")
		if before {
			if len(calls) != 0 {
				t.Fatal(calls)
			}
			f.expect("select severity=0 from problem")
		} else if !slices.Equal(calls, []string{"A"}) {
			t.Fatal(calls)
		}
	}
}

func TestAlertEventRetryAfterProblemRetention(t *testing.T) {
	f := setup(t)
	f.media()
	id := f.open(f.tr)
	f.next(false)
	ctx := t.Context()
	a, err := f.GetAlert(ctx, f.number("select alertid from alerts"))
	f.check(err)
	f.sql("update alerts set status=1")
	now := time.Now()
	f.check(f.CloseProblem(ctx, f.tr, now.AddDate(0, 0, -40).Unix()))
	f.next(false) // Process the separate recovery job.
	f.check(f.CleanupClosedProblems(ctx, now.AddDate(0, 0, -30).Unix()))
	f.expect("select count(*)=0 from problem")
	if _, err = f.RetryAlert(ctx, a.AlertID); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	// Simulate an orphaned pending row left by a previous binary.
	f.sql("update alerts set status=0,next_attempt_at=0")
	d := New(f.Postgres, zerolog.Nop())
	d.sender = func(model.MediaType) (notification.Sender, error) { t.Fatal("stale send"); return nil, nil }
	d.processPending(ctx)
	f.sql("update alerts set next_attempt_at=0")
	if _, err = f.ClaimDelivery(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	f.expect("select status=3 and last_error<>'' from alerts")
	f.check(f.CleanupEvents(ctx, now.Unix()+100))
	f.expect("select count(*)=0 from events where eventid=$1", id)
}

func TestAlertEventCheckUnavailable(t *testing.T) {
	f := setup(t)
	f.media()
	id := f.open(f.tr)
	f.next(false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d, err := f.ClaimDelivery(t.Context(), time.Minute)
	f.check(err)
	if d.EventID != id {
		t.Fatal(d)
	}
	if err = f.CheckDelivery(ctx, d); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.sql("alter table problem rename to unavailable; create table problem(invalid int)")
	if err = f.CheckDelivery(t.Context(), d); err == nil || errors.Is(err, store.ErrOpeningClosed) {
		t.Fatal(err)
	}
	f.sql("drop table problem;alter table unavailable rename to problem")
	f.expect("select status=0 from alerts")
	f.check(f.CheckDelivery(t.Context(), d))
}

func TestAlertDeliveryCycleStartFailure(t *testing.T) {
	f := setup(t)
	f.step()
	f.sql(`create function reject_start() returns trigger language plpgsql as $$
 begin raise exception 'cannot start cycle'; end$$;
 create trigger reject_start before update of active_step_id on alerts
 for each row when (new.active_step_id is not null) execute function reject_start()`)
	a := New(f.Postgres, zerolog.Nop())
	var calls []string
	a.sender = senderFactory(sendFunc(func(m notification.Message) error {
		calls = append(calls, m.To)
		return nil
	}))
	a.processPending(t.Context())
	if len(calls) != 0 {
		t.Fatal("send before durable cycle", calls)
	}
	f.expect("select active_step_id is null and retries=0 and status=0 from alerts")
	f.expect("select count(*)=0 from alert_deliveries")
	f.expect("select severity=0 from problem")
	f.sql("drop trigger reject_start on alerts")
	f.expire()
	a.processPending(t.Context())
	if !slices.Equal(calls, []string{"A", "B"}) {
		t.Fatal(calls)
	}
	f.expect("select severity=5 from problem")
	f.expect("select active_step_id is null from alerts")
	f.expect("select count(*)=1 and min(status)=1 from alert_deliveries")
}

func TestAlertDeliveryRecipientOwnership(t *testing.T) {
	for _, state := range []string{"closed", "expired", "deleted", "last"} {
		t.Run(state, func(t *testing.T) {
			f := setup(t)
			f.step()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			a := New(f.Postgres, zerolog.Nop())
			a.sender = senderFactory(sendFunc(func(m notification.Message) error {
				calls = append(calls, m.To)
				switch state {
				case "closed":
					f.check(f.CloseProblem(t.Context(), f.tr, time.Now().Unix()))
				case "expired":
					f.expire()
				case "deleted":
					f.sql("delete from escalation_steps")
				case "last":
					if m.To == "A" {
						return nil
					}
				}
				cancel()
				return nil
			}))
			a.processPending(ctx)
			if state == "last" {
				f.expect("select count(*)=2 from escalation_recipient_progress")
				f.expire()
				f.sql("update alerts set next_attempt_at=0")
				b := New(f.peer(), zerolog.Nop())
				b.sender = a.sender
				b.processPending(t.Context())
				if !slices.Equal(calls, []string{"A", "B"}) {
					t.Fatal(calls)
				}
				f.expect("select count(*)=1 and min(status)=1 from alert_deliveries")
				f.expect("select active_step_id is null from alerts")
				return
			}
			if !slices.Equal(calls, []string{"A"}) {
				t.Fatal(calls)
			}
			f.expect("select count(*)=0 from escalation_recipient_progress")
			f.expect("select count(*)=0 from alert_deliveries")
		})
	}
}

func TestAlertDeliveryResumeExactStep(t *testing.T) {
	for _, order := range []string{"active-first", "active-last"} {
		t.Run(order, func(t *testing.T) {
			f := setup(t)
			f.step()
			ctx := t.Context()
			steps, err := f.ListEscalationSteps(ctx, f.number("select escalationid from escalation_steps"))
			f.check(err)
			first := steps[0]
			second := first
			second.StepID = 0
			if order == "active-first" {
				f.sql(`update escalation_steps set send_to='["C"]', severity=null`)
				second.DelaySeconds = 3600
			} else {
				f.sql("update escalation_steps set delay_seconds=3600")
				second.SendTo = []string{"C"}
				second.Severity = nil
			}
			second, err = f.AddEscalationStep(ctx, second)
			f.check(err)
			active, other := second, first
			if order == "active-first" {
				active, other = first, second
			}
			var calls, ids []string
			factory := senderFactory(sendFunc(func(m notification.Message) error {
				calls = append(calls, m.To)
				ids = append(ids, m.ID)
				if len(ids) == 1 {
					return errors.New("temporary refusal")
				}
				return nil
			}))
			a := New(f.Postgres, zerolog.Nop())
			a.sender = factory
			a.processPending(ctx)
			f.expect("select active_step_id=$1 and retries=1 and delivery_lease_until is null from alerts", active.StepID)
			f.expect("select severity=0 from problem")
			f.sql("update alerts set next_attempt_at=0")
			d := f.claim()
			if _, _, err = f.BeginEscalationCycle(ctx, d, other); !errors.Is(err, store.ErrConflict) {
				t.Fatal(err)
			}
			f.expect("select severity=0 from problem")
			f.expire()
			b := New(f.peer(), zerolog.Nop())
			b.sender = factory
			b.processPending(ctx)
			if !slices.Equal(calls, []string{"C", "C"}) || ids[0] == "" || ids[0] != ids[1] {
				t.Fatal(calls, ids)
			}
			f.expect("select severity=0 from problem")
			f.expect("select count(*)=2 and count(*) filter(where status=2)=1 and count(*) filter(where status=1)=1 from alert_deliveries")
			f.expect("select active_step_id is null from alerts")
		})
	}
}
