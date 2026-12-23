package alerter

import (
	"context"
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

func (s *checkFailure) CheckOpeningAlert(ctx context.Context, id, event uint64) (bool, error) {
	s.calls++
	if s.calls == 3 {
		return false, context.DeadlineExceeded
	}
	return s.Store.CheckOpeningAlert(ctx, id, event)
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
	f.sql("update alerts set next_attempt_at=0")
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
	a.Status = 1
	f.check(f.UpdateAlert(ctx, a))
	now := time.Now()
	f.check(f.CloseProblem(ctx, f.tr, now.AddDate(0, 0, -40).Unix()))
	f.check(f.CleanupClosedProblems(ctx, now.AddDate(0, 0, -30).Unix()))
	f.expect("select count(*)=0 from problem")
	a, err = f.GetAlert(ctx, a.AlertID)
	f.check(err)
	a.Status = 0
	a.NextAttemptAt = 0
	f.check(f.UpdateAlert(ctx, a))
	d := New(f.Postgres, zerolog.Nop())
	d.sender = func(model.MediaType) (notification.Sender, error) { t.Fatal("stale send"); return nil, nil }
	d.processPending(ctx)
	f.sql("update alerts set next_attempt_at=0")
	pending, err := f.ListPendingAlerts(ctx, 10)
	f.check(err)
	if len(pending) != 0 {
		t.Fatal("orphaned pending", len(pending))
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
	alert := f.number("select alertid from alerts")
	if active, err := f.CheckOpeningAlert(ctx, alert, id); err == nil || active {
		t.Fatal(active, err)
	}
	f.sql("alter table problem rename to unavailable; create table problem(invalid int)")
	if active, err := f.CheckOpeningAlert(t.Context(), alert, id); err == nil || active {
		t.Fatal(active, err)
	}
	f.sql("drop table problem;alter table unavailable rename to problem")
	f.expect("select status=0 from alerts")
	active, err := f.CheckOpeningAlert(t.Context(), alert, id)
	if err != nil || !active {
		t.Fatal(active, err)
	}
}
