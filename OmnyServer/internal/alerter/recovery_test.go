package alerter

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

func recoveryFixture(t *testing.T) *fixture {
	f := setup(t)
	mt := f.media()
	u := f.number("insert into users(username,passwd) values('receiver','disabled') returning userid")
	f.sql("insert into user_media(userid,mediatypeid,sendto) values($1,$2,'receiver@example.test')", u, mt)
	f.sql(`insert into action_operations(actionid,op_type,mediatypeid,userid,subject,message)
 values($1,'recovery',$2,$3,'{TRIGGER.NAME}','{EVENT.ID}')`, f.action, mt, u)
	return f
}
func (f *fixture) recoverOpening(o uint64) uint64 {
	f.Helper()
	r, err := f.RecoverProblem(f.Context(), f.tr, o, 100)
	f.check(err)
	if r == 0 {
		f.Fatal("no recovery")
	}
	f.expect("select count(*)=1 from alert_event_jobs where eventid=$1 and recovery_of=$2", r, o)
	return r
}
func (f *fixture) receive() []notification.Message {
	f.Helper()
	var messages []notification.Message
	a := New(f.peer(), zerolog.Nop())
	a.sender = senderFactory(sendFunc(func(m notification.Message) error {
		if m.ID == "" || m.To != "receiver@example.test" {
			f.Fatal("invalid destination or ID")
		}
		messages = append(messages, m)
		return nil
	}))
	a.processPending(f.Context())
	return messages
}

func TestAlertRecoveryEndToEnd(t *testing.T) {
	f := recoveryFixture(t)
	e := trigger.NewEngine(f.Postgres, nil, zerolog.Nop())
	var channels []string
	e.SetBroadcast(func(c string, _ any) { channels = append(channels, c) })
	evaluate := func() { f.check(e.ProcessItem(t.Context(), f.item)) }
	f.sql("update triggers set expression='1<0'")
	evaluate()
	f.sql("update triggers set expression='1>0'")
	evaluate()
	f.next(false)
	d := f.claim()
	f.sql("update triggers set expression='1<0',description='changed',priority=5")
	evaluate()
	evaluate()
	if !slices.Equal(channels, []string{"problems", "events", "problems", "events"}) {
		t.Fatal(channels)
	}
	f.expect("select count(*)=2 from events")
	r := f.number("select r_eventid from problem")
	f.expect(`select count(*)=1 from problem p join events o using(eventid) join events r on r.eventid=p.r_eventid
 where o.value=1 and r.value=0 and o.objectid=r.objectid and r.objectid=p.objectid and p.eventid=$1 and r.eventid=$2 and r.name='test' and r.severity=0`, d.EventID, r)
	f.expect("select status=3 and delivery_lease_until is null and active_step_id is null from alerts")
	f.rejectOld(d)
	f.next(false)
	m := f.receive()
	if len(m) != 1 || m[0].Subject != "[RECOVERED] test" || m[0].Body != fmt.Sprint(r) {
		t.Fatal(m)
	}
	f.expect(`select count(*)=1 from alerts a join alert_deliveries h using(alertid)
 where a.eventid=$1 and a.status=1 and h.status=1 and a.idempotency_key=$2 and escalation_id is null
 and dedupe_key='recovery:v2:'||a.eventid||':'||a.actionid||':'||(select operationid from action_operations where op_type='recovery')`, r, m[0].ID)
}

func TestAlertRecoveryTwoCycles(t *testing.T) {
	f := recoveryFixture(t)
	ctx := t.Context()
	var jobs []store.AlertJob
	for range 2 {
		p, err := f.CreateProblem(ctx, model.Problem{ObjectID: f.tr, Clock: 100, Name: "opening"})
		f.check(err)
		f.next(false)
		r := f.recoverOpening(p.EventID)
		j, err := f.ClaimAlertJob(ctx)
		f.check(err)
		if j.EventID != r {
			t.Fatal(j)
		}
		jobs = append(jobs, j)
		if n, err := f.RecoverProblem(ctx, f.tr, p.EventID, 100); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	}
	f.sql(`insert into alerts(eventid,actionid,dedupe_key,status) select min(eventid),min(actionid),'recovery:1:1:2',1 from alerts`)
	slices.Reverse(jobs)
	var ids []string
	for _, j := range jobs {
		keys, err := f.PlanAlertJob(ctx, j, alerting.PlanRecovery)
		f.check(err)
		_, err = f.EnqueueAlert(ctx, j, keys[0])
		f.check(err)
		if _, err = f.EnqueueAlert(ctx, j, keys[0]); !errors.Is(err, store.ErrConflict) {
			t.Fatal(err)
		}
		msgs := f.receive()
		if len(msgs) != 1 || msgs[0].Body != fmt.Sprint(j.EventID) || slices.Contains(ids, msgs[0].ID) {
			t.Fatal(msgs)
		}
		ids = append(ids, msgs[0].ID)
	}
	f.expect("select count(*)=2 and count(distinct eventid)=2 and count(distinct dedupe_key)=2 from alerts where dedupe_key like 'recovery:v2:%' and status=1")
	f.expect("select count(*)=2 from alert_deliveries where status=1")
}

type pausedOpening struct {
	store.Store
	ready, resume chan struct{}
}

func (s pausedOpening) GetOpenProblemByObject(ctx context.Context, id uint64) (model.Problem, error) {
	pr, err := s.Store.GetOpenProblemByObject(ctx, id)
	close(s.ready)
	select {
	case <-s.resume:
		return pr, err
	case <-ctx.Done():
		return pr, ctx.Err()
	}
}
func TestAlertRecoveryStaleTransition(t *testing.T) {
	f := recoveryFixture(t)
	o := f.open(f.tr)
	f.next(false)
	f.sql("update triggers set expression='1<0'")
	s := pausedOpening{f.peer(), make(chan struct{}), make(chan struct{})}
	e := trigger.NewEngine(s, nil, zerolog.Nop())
	e.SetBroadcast(func(string, any) { t.Error("stale broadcast") })
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.ProcessItem(ctx, f.item) }()
	select {
	case <-s.ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	f.recoverOpening(o)
	b := f.open(f.tr)
	close(s.resume)
	f.check(<-done)
	f.expect("select r_eventid is null from problem where eventid=$1", b)
	f.expect("select count(*)=1 from events where value=0")
	f.expect("select count(*)=1 from alert_event_jobs where recovery_of is not null")
}

func TestAlertRecoveryConcurrent(t *testing.T) {
	f := recoveryFixture(t)
	ctx := t.Context()
	o := f.open(f.tr)
	f.next(false)
	peer := f.peer()
	var wg sync.WaitGroup
	start := make(chan struct{})
	result := make(chan uint64, 2)
	for _, p := range []*store.Postgres{f.Postgres, peer} {
		wg.Go(func() {
			<-start
			r, err := p.RecoverProblem(ctx, f.tr, o, 100)
			if err != nil {
				t.Error(err)
			}
			result <- r
		})
	}
	close(start)
	wg.Wait()
	if (<-result == 0) == (<-result == 0) {
		t.Fatal("expected one winner")
	}
	f.expect("select count(*)=1 from events where value=0")
	a, err := f.ClaimAlertJob(ctx)
	f.check(err)
	if _, err = peer.ClaimAlertJob(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	f.sql("update alert_event_jobs set lease_until=now() where eventid=$1", a.EventID)
	b, err := peer.ClaimAlertJob(ctx)
	f.check(err)
	if b.Attempt != a.Attempt+1 {
		t.Fatal(b)
	}
	if _, err = f.PlanAlertJob(ctx, a, alerting.PlanRecovery); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	keys, err := peer.PlanAlertJob(ctx, b, alerting.PlanRecovery)
	f.check(err)
	if _, err = f.EnqueueAlert(ctx, a, keys[0]); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	_, err = peer.EnqueueAlert(ctx, b, keys[0])
	f.check(err)
	if err = f.RetryAlertJob(ctx, a, "late", time.Second); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	f.expect("select outcome='queued' and attempt=2 and last_error='' from alert_event_jobs where eventid=$1", b.EventID)
	if len(f.receive()) != 1 {
		t.Fatal("not delivered")
	}
}

func TestAlertRecoveryLateFlags(t *testing.T) {
	f := setup(t)
	o := f.open(f.tr)
	f.next(false)
	r := f.recoverOpening(o)
	f.sql("update alert_event_jobs set available_at=now()+interval '1 hour' where eventid=$1", r)
	f.step()
	b := f.number("select eventid from problem where r_eventid is null")
	f.sql("update alerts set active_step_id=(select stepid from escalation_steps) where eventid=$1", b)
	f.sql("insert into action_operations(actionid,op_type,ack_problem,close_problem,set_severity,mediatypeid) select $1,'recovery',true,true,5,max(mediatypeid) from media_types", f.action)
	f.sql("insert into action_operations(actionid,op_type,set_severity) values($1,'recovery',0)", f.action)
	f.sql("update problem set severity=2 where eventid=$1", o)
	f.sql("update alert_event_jobs set available_at=now() where eventid=$1", r)
	f.inject("alert_event_operations", "true")
	f.next(true)
	f.expect("select severity=2 and acknowledged=0 from problem where eventid=$1", o)
	f.sql("drop trigger fail on alert_event_operations")
	f.inject("alerts", "true")
	f.sql("update alert_event_jobs set available_at=now() where finished_at is null")
	f.next(true)
	f.expect("select acknowledged=1 and severity=0 and r_eventid=$2 from problem where eventid=$1", o, r)
	f.sql("update problem set severity=3 where eventid=$1", o)
	f.sql("drop trigger fail on alerts")
	f.retry()
	f.expect("select severity=3 from problem where eventid=$1", o)
	f.expect("select count(*)=1 from events where value=0")
	f.expect("select acknowledged=0 and severity=0 and r_eventid is null from problem where eventid=$1", b)
	f.expect("select status=0 and active_step_id is not null from alerts where eventid=$1", b)
	f.expect("select count(*)=1 and count(escalation_id)=0 from alerts where eventid=$1", r)
}

func TestAlertRecoveryConditionOrder(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		f := recoveryFixture(t)
		o := f.open(f.tr)
		f.next(false)
		f.recoverOpening(o)
		other := f.number("insert into actions(name) values('excluded') returning actionid")
		f.sql("insert into action_operations(actionid,op_type,mediatypeid) select $1,'recovery',mediatypeid from user_media", other)
		conditions := []model.ActionCondition{
			{ActionID: other, ConditionType: alerting.CondSeverity, Operator: alerting.OpEqual, Value: "bad"},
			{ActionID: other, ConditionType: alerting.CondName, Operator: alerting.OpEqual, Value: "different"},
		}
		if reverse {
			slices.Reverse(conditions)
		}
		for _, c := range conditions {
			_, err := f.AddActionCondition(t.Context(), c)
			f.check(err)
		}
		f.next(false)
		f.expect("select count(*)=0 from alerts where actionid=$1", other)
		if len(f.receive()) != 1 {
			t.Fatal("unrelated action blocked recovery")
		}
	}
}
