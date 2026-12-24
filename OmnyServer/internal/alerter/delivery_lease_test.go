package alerter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

func (f *fixture) queue() {
	f.media()
	f.open(f.tr)
	f.next(false)
}
func (f *fixture) peer() *store.Postgres {
	b, err := store.NewPostgres(f.Context(), f.dsn)
	f.check(err)
	f.Cleanup(b.Close)
	return b
}
func (f *fixture) claim() store.Delivery {
	d, err := f.ClaimDelivery(f.Context(), time.Minute)
	f.check(err)
	return d
}
func (f *fixture) expire() {
	f.sql("update alerts set delivery_lease_until=clock_timestamp() where status=0")
}
func (f *fixture) snapshot() string {
	var s string
	f.check(f.db.QueryRow(f.Context(), `select jsonb_build_array(
 (select jsonb_agg(a order by alertid) from alerts a),
 (select jsonb_agg(d order by deliveryid) from alert_deliveries d),
 (select jsonb_agg(p order by recipient) from escalation_recipient_progress p),
 (select jsonb_agg(p order by eventid) from problem p))::text`).Scan(&s))
	return s
}
func (f *fixture) rejectOld(d store.Delivery) {
	f.Helper()
	ctx := f.Context()
	before := f.snapshot()
	severity := 4
	step := model.EscalationStep{StepID: 1, Step: 1, Severity: &severity}
	_, _, cycleErr := f.BeginEscalationCycle(ctx, d, step)
	for _, err := range []error{
		cycleErr,
		f.RenewDelivery(ctx, d, time.Minute), f.CheckDelivery(ctx, d),
		f.FinishDelivery(ctx, d, store.DeliveryResult{Delay: time.Minute}),
		f.FinishDelivery(ctx, d, store.DeliveryResult{Status: 2, Outcome: 2, Retries: 5}),
		f.FinishDelivery(ctx, d, store.DeliveryResult{Status: 1, Outcome: 1, Retries: 1}),
		f.ConfirmEscalationRecipient(ctx, d, step, 0, []byte("stale")),
	} {
		if !errors.Is(err, store.ErrLeaseLost) && !errors.Is(err, store.ErrOpeningClosed) {
			f.Fatal(err)
		}
	}
	if f.snapshot() != before {
		f.Fatal("stale mutation")
	}
}

func TestAlertDeliveryStaleOwner(t *testing.T) {
	f := setup(t)
	f.queue()
	b := f.peer()
	ctx := t.Context()
	f.sql("update alerts set idempotency_key='',retries=1")
	a := f.claim()
	f.sql("update alerts set next_attempt_at=0")
	if _, err := b.ClaimDelivery(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	f.expire()
	f.rejectOld(a)
	winner, err := b.ClaimDelivery(ctx, time.Minute)
	f.check(err)
	if a.Generation >= winner.Generation || a.IdempotencyKey == "" || a.IdempotencyKey != winner.IdempotencyKey {
		t.Fatal("identity")
	}
	f.rejectOld(a)
	f.check(b.FinishDelivery(ctx, winner, store.DeliveryResult{Status: 1, Outcome: 1, Retries: 2}))
	f.rejectOld(a)
	f.rejectOld(winner)
	f.expect("select status=1 and retries=2 and sent_at>0 and delivery_lease_until is null from alerts")
	f.expect("select count(*)=1 and min(attempt)=2 from alert_deliveries")
	f.sql("update alerts set status=2")
	f.rejectOld(a)
	_, err = b.RetryAlert(ctx, a.AlertID)
	f.check(err)
	d := f.claim()
	if d.Generation <= winner.Generation || d.IdempotencyKey != a.IdempotencyKey || d.Retries != 2 {
		t.Fatal("manual retry reset")
	}
	f.check(f.CloseProblem(ctx, f.tr, time.Now().Unix()))
	f.rejectOld(a)
	f.rejectOld(d)
	f.expect("select status=3 and delivery_lease_until is null from alerts")
}

type contextSender func(context.Context, notification.Message) error

func (fn contextSender) Send(ctx context.Context, m notification.Message) error { return fn(ctx, m) }
func senderFactory(fn notification.Sender) func(model.MediaType) (notification.Sender, error) {
	return func(model.MediaType) (notification.Sender, error) { return fn, nil }
}

func TestAlertDeliveryLease(t *testing.T) {
	f := setup(t)
	f.queue()
	b := f.peer()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	f.sql("update alerts set next_attempt_at=floor(extract(epoch from now()))+3600")
	if _, err := f.ClaimDelivery(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	f.sql("update alerts set next_attempt_at=floor(extract(epoch from now()))")
	d := New(f.Postgres, zerolog.Nop())
	d.ttl = 900 * time.Millisecond
	calls := 0
	d.sender = senderFactory(contextSender(func(ctx context.Context, m notification.Message) error {
		calls++
		initial := f.number("select floor(extract(epoch from delivery_lease_until)*1000) from alerts")
		for ctx.Err() == nil {
			if _, err := b.ClaimDelivery(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
				t.Fatal(err)
			}
			now := f.number("select floor(extract(epoch from delivery_lease_until)*1000) from alerts")
			if now >= initial+950 {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		f.check(ctx.Err())
		f.expect("select retries=0 and delivery_generation=1 from alerts")
		return nil
	}))
	d.processPending(ctx)
	if calls != 1 {
		t.Fatal(calls)
	}
	f.expect("select status=1 and delivery_lease_until is null from alerts")
}

func TestAlertDeliveryAtomicResult(t *testing.T) {
	f := setup(t)
	f.queue()
	ctx := t.Context()
	b := f.peer()
	for _, failure := range []bool{false, true} {
		for _, stage := range []string{"history", "status"} {
			f.sql("update alerts set status=0,next_attempt_at=0,retries=0;delete from alert_deliveries")
			if stage == "history" {
				f.inject("alert_deliveries", "true")
			} else {
				f.sql("create or replace function fail_update() returns trigger language plpgsql as $$begin raise exception 'private';end$$;create trigger fail before update on alerts for each row when (new.retries=1) execute function fail_update()")
			}
			var log bytes.Buffer
			d := New(b, zerolog.New(&log))
			var ids []string
			d.sender = senderFactory(sendFunc(func(m notification.Message) error {
				ids = append(ids, m.ID)
				if failure {
					return errors.New("private")
				}
				return nil
			}))
			d.processPending(ctx)
			f.expect("select count(*)=0 from alert_deliveries")
			f.expect("select status=0 and retries=0 and delivery_lease_until is not null from alerts")
			if !strings.Contains(log.String(), "finish") || strings.Contains(log.String(), "private") {
				t.Fatal(log.String())
			}
			if stage == "history" {
				f.sql("drop trigger fail on alert_deliveries")
			} else {
				f.sql("drop trigger fail on alerts")
			}
			f.expire()
			d.processPending(ctx)
			if len(ids) != 2 || ids[0] == "" || ids[0] != ids[1] {
				t.Fatal("unstable retry")
			}
			f.expect("select count(*)=1 and bool_and(error not like '%private%') from alert_deliveries")
			if failure {
				f.expect("select status=0 and retries=1 and last_error='send_failed' and next_attempt_at>=extract(epoch from now())+29 from alerts")
			} else {
				f.expect("select status=1 and sent_at>0 and last_error='' from alerts")
			}
		}
	}
}

func TestAlertDeliveryEscalation(t *testing.T) {
	for _, fail := range []bool{false, true} {
		f := setup(t)
		f.step()
		ctx := t.Context()
		b := New(f.peer(), zerolog.Nop())
		a := New(f.Postgres, zerolog.Nop())
		var calls, ids []string
		b.sender = senderFactory(sendFunc(func(m notification.Message) error {
			calls = append(calls, "new-"+m.To)
			ids = append(ids, m.ID)
			return nil
		}))
		var saved string
		a.sender = senderFactory(sendFunc(func(m notification.Message) error {
			calls = append(calls, "old-"+m.To)
			ids = append(ids, m.ID)
			f.expire()
			b.processPending(ctx)
			saved = f.snapshot()
			if fail {
				return errors.New("late")
			}
			return nil
		}))
		a.processPending(ctx)
		if !slices.Equal(calls, []string{"old-A", "new-A", "new-B"}) || ids[0] != ids[1] || ids[1] == ids[2] || saved != f.snapshot() {
			t.Fatal(calls)
		}
		f.expect("select count(*)=1 and min(status)=1 from alert_deliveries")
		f.expect("select count(*)=2 from escalation_recipient_progress")
	}
}

func TestAlertDeliveryProcessExit(t *testing.T) {
	if dsn := os.Getenv("OMNY_DELIVERY_CHILD"); dsn != "" {
		p, err := store.NewPostgres(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		d := New(p, zerolog.Nop())
		d.ttl = 2 * time.Second
		if os.Getenv("OMNY_EXIT_STAGE") == "claim" {
			a, err := p.ClaimDelivery(t.Context(), d.ttl)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Println("claim", a.IdempotencyKey)
			os.Exit(56)
		}
		d.sender = senderFactory(sendFunc(func(m notification.Message) error { fmt.Println("accepted", m.ID); os.Exit(56); return nil }))
		d.processPending(t.Context())
		t.Fatal("no send")
	}
	for _, stage := range []string{"claim", "accepted"} {
		f := setup(t)
		f.queue()
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAlertDeliveryProcessExit$")
		cmd.Env = append(os.Environ(), "OMNY_DELIVERY_CHILD="+f.dsn, "OMNY_EXIT_STAGE="+stage)
		out, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState.ExitCode() != 56 {
			t.Fatal("child did not reach barrier", err)
		}
		start := time.Now()
		if _, err = f.ClaimDelivery(ctx, time.Minute); !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		d := New(f.Postgres, zerolog.Nop())
		var ids []string
		d.sender = senderFactory(sendFunc(func(m notification.Message) error { ids = append(ids, m.ID); return nil }))
		for len(ids) == 0 && ctx.Err() == nil {
			time.Sleep(40 * time.Millisecond)
			d.processPending(ctx)
		}
		if len(ids) != 1 || !strings.Contains(string(out), stage+" "+ids[0]) {
			t.Fatal("operation changed")
		}
		t.Log(stage, time.Since(start))
		f.expect("select delivery_generation=2 and status=1 from alerts")
		f.expect("select count(*)=1 from alert_deliveries")
	}
}
