package alerter

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

type uncertainFinish struct {
	store.Store
	accepted bool
	checked  bool
	d        store.Delivery
}

func (s *uncertainFinish) FinishDelivery(ctx context.Context, d store.Delivery, r store.DeliveryResult) error {
	if s.checked {
		return s.Store.FinishDelivery(ctx, d, r)
	}
	s.d = d
	if s.accepted {
		if err := s.Store.FinishDelivery(ctx, d, r); err != nil {
			return err
		}
	}
	return store.ErrCommitUnknown
}
func (s *uncertainFinish) DeliveryRecorded(ctx context.Context, d store.Delivery) (bool, error) {
	ok, err := s.Store.DeliveryRecorded(ctx, d)
	s.checked = ok == s.accepted && err == nil
	return ok, err
}

func TestAlertDeliveryUnknownCommit(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		f := setup(t)
		f.queue()
		s := &uncertainFinish{Store: f.Postgres, accepted: accepted}
		var buf bytes.Buffer
		d := New(s, zerolog.New(&buf))
		calls := 0
		d.sender = senderFactory(sendFunc(func(notification.Message) error { calls++; return nil }))
		d.processPending(t.Context())
		if !s.checked || calls != 1 || !strings.Contains(buf.String(), "commit_unknown") {
			t.Fatal(s.checked, calls, buf.String())
		}
		result := store.DeliveryResult{Status: 1, Outcome: 1, Retries: 1}
		err := f.FinishDelivery(t.Context(), s.d, result)
		if !errors.Is(err, store.ErrLeaseLost) {
			t.Fatal(err)
		}
		d.processPending(t.Context())
		if calls != 1 {
			t.Fatal(calls)
		}
		f.expect("select count(*)=1 from alert_deliveries")
		f.expect("select status=1 and retries=1 from alerts")
	}
}

func TestAlertDeliveryLostConnection(t *testing.T) {
	f := setup(t)
	f.queue()
	ctx := t.Context()
	dead := f.peer()
	dead.Close()
	if _, err := dead.ClaimDelivery(ctx, time.Minute); err == nil || errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	d := f.claim()
	if err := dead.FinishDelivery(ctx, d, store.DeliveryResult{Status: 1, Outcome: 1}); err == nil {
		t.Fatal("closed pool")
	}
	f.expire()
	a := New(f.peer(), zerolog.Nop())
	a.ttl = time.Second
	stopped := false
	a.sender = senderFactory(contextSender(func(ctx context.Context, m notification.Message) error {
		a.store.Close()
		select {
		case <-ctx.Done():
			stopped = true
			return ctx.Err()
		case <-time.After(2 * time.Second):
			t.Fatal("send survived loss of renewal")
			return nil
		}
	}))
	a.processPending(ctx)
	if !stopped {
		t.Fatal("sender never started")
	}
	f.expect("select count(*)=0 from alert_deliveries")
	f.expire()
	winner := f.claim()
	f.rejectOld(d)
	f.check(f.FinishDelivery(ctx, winner, store.DeliveryResult{Status: 1, Outcome: 1, Retries: 1}))
}

func TestAlertDeliveryExpiryUnderLock(t *testing.T) {
	f := setup(t)
	f.queue()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := f.ClaimDelivery(ctx, 500*time.Millisecond)
	f.check(err)
	f.sql("begin;select from alerts for update")
	done := make(chan error, 1)
	go func() { done <- f.RenewDelivery(ctx, d, time.Minute) }()
	f.sql("select pg_sleep(0.65);commit")
	if err := <-done; !errors.Is(err, store.ErrLeaseLost) {
		t.Fatal(err)
	}
	f.rejectOld(d)
	if f.claim().Generation <= d.Generation {
		t.Fatal("not recovered")
	}
}

func TestAlertDeliveryProgress(t *testing.T) {
	for _, fault := range []string{"send", "confirmation", "finish"} {
		f := setup(t)
		f.step()
		var calls, ids []string
		fn := senderFactory(sendFunc(func(m notification.Message) error {
			calls = append(calls, m.To)
			ids = append(ids, m.ID)
			if fault == "send" && len(calls) == 2 {
				return errors.New("reject")
			}
			return nil
		}))
		switch fault {
		case "confirmation":
			f.inject("escalation_recipient_progress", "true")
		case "finish":
			f.inject("alert_deliveries", "true")
		}
		run := func() { d := New(f.Postgres, zerolog.Nop()); d.sender = fn; d.processPending(t.Context()) }
		run()
		switch fault {
		case "confirmation":
			f.sql("drop trigger fail on escalation_recipient_progress")
		case "finish":
			f.sql("drop trigger fail on alert_deliveries")
		}
		f.expect("select count(*)=0 from alert_deliveries where status=1")
		f.expire()
		f.sql("update alerts set next_attempt_at=0")
		run()
		want := map[string][]string{"send": {"A", "B", "B"}, "confirmation": {"A", "A", "B"}, "finish": {"A", "B"}}[fault]
		if !slices.Equal(calls, want) {
			t.Fatal(fault, calls)
		}
		for i := range calls {
			for j := range calls {
				if (calls[i] == calls[j]) != (ids[i] == ids[j]) {
					t.Fatal("wrong recipient key")
				}
			}
		}
		f.expect("select count(*)=1 from alert_deliveries where status=1")
		f.sql("update alert_deliveries set sent_at=sent_at-3600;update alerts set next_attempt_at=0")
		run()
		if len(ids) != len(want)+2 || slices.Contains(ids[:len(want)], ids[len(want)]) {
			t.Fatal("cycle key")
		}
	}
}

func TestAlertDeliveryCloseDuringSend(t *testing.T) {
	for _, success := range []bool{true, false} {
		f := setup(t)
		f.queue()
		a := New(f.Postgres, zerolog.Nop())
		var next uint64
		a.sender = senderFactory(sendFunc(func(m notification.Message) error {
			f.check(f.CloseProblem(t.Context(), f.tr, time.Now().Unix()))
			next = f.open(f.tr)
			if success {
				return nil
			}
			return errors.New("late")
		}))
		a.processPending(t.Context())
		f.expect("select status=3 and delivery_lease_until is null and retries=0 from alerts")
		f.expect("select count(*)=0 from alert_deliveries")
		f.expect("select r_eventid is null from problem where eventid=$1", next)
	}
}

type unavailableMedia struct{ store.Store }

func (unavailableMedia) ListUserMedia(context.Context, uint64) ([]model.UserMedia, error) {
	return nil, errors.New("private")
}
func TestAlertDeliveryPolicy(t *testing.T) {
	for i := range 5 {
		r := outcome(store.DeliveryResult{Retries: i}, false, true)
		if r.Retries != i+1 || r.Outcome != 2 || (i == 4) != (r.Status == 2) || i < 4 && r.Delay != 30*time.Second<<i {
			t.Fatal(r)
		}
	}
	f := setup(t)
	f.queue()
	f.sql("update media_types set status=1")
	a := New(f.Postgres, zerolog.Nop())
	a.processPending(t.Context())
	f.expect("select status=0 and retries=0 and delivery_lease_until is null and next_attempt_at>extract(epoch from now()) from alerts")
	f.sql("update media_types set status=0;update alerts set next_attempt_at=0")
	d := f.claim()
	user := uint64(1)
	d.UserID = &user
	a = New(unavailableMedia{f.Postgres}, zerolog.Nop())
	a.sender = senderFactory(sendFunc(func(notification.Message) error { t.Fatal("fallback after read failure"); return nil }))
	a.deliver(t.Context(), d, time.Now())
	f.expect("select last_error='recipient_read' and status=0 and retries=0 from alerts")
	f.sql("update alerts set mediatypeid=null,next_attempt_at=0")
	a.processPending(t.Context())
	f.expect("select status=2 and last_error='missing_media' from alerts")
	f.expect("select count(*)=0 from alert_deliveries")
}

func TestAlertDeliveryShutdown(t *testing.T) {
	f := setup(t)
	f.queue()
	a := New(f.Postgres, zerolog.Nop())
	a.interval = 10 * time.Millisecond
	for i := range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		started := make(chan struct{})
		a.sender = senderFactory(contextSender(func(ctx context.Context, m notification.Message) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}))
		done := make(chan struct{})
		if i == 0 {
			cancel()
		}
		if i == 1 {
			f.sql("update alerts set next_attempt_at=4102444800")
		}
		if i == 2 {
			f.sql("update alerts set next_attempt_at=0")
		}
		go func() { defer close(done); a.Run(ctx) }()
		if i == 2 {
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("not started")
			}
		} else {
			time.Sleep(40 * time.Millisecond)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("shutdown blocked")
		}
	}
	f.expect("select status=0 and delivery_generation=1 and retries=0 from alerts")
	f.expect("select count(*)=0 from alert_deliveries")
}
