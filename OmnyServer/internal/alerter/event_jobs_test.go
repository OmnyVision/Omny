package alerter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

type fixture struct {
	*testing.T
	*store.Postgres
	db                   *pgx.Conn
	dsn                  string
	item, tr, action, op uint64
}

func (f *fixture) check(err error) {
	f.Helper()
	if err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) sql(q string, args ...any) {
	f.Helper()
	_, err := f.db.Exec(f.Context(), q, args...)
	f.check(err)
}

func (f *fixture) number(q string, args ...any) uint64 {
	f.Helper()
	var n uint64
	f.check(f.db.QueryRow(f.Context(), q, args...).Scan(&n))
	return n
}

func setup(t *testing.T) *fixture {
	dsn := os.Getenv("OMNY_TREND_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable TimescaleDB")
	}
	f := &fixture{T: t}
	db, err := pgx.Connect(t.Context(), dsn)
	f.check(err)
	f.db = db
	schema := fmt.Sprintf("opening_%d", time.Now().UnixNano())
	f.sql("CREATE SCHEMA " + schema)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		defer db.Close(ctx)
		if _, err := db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	f.sql("SET search_path=" + schema + ",public")
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	f.dsn = dsn + sep + "search_path=" + schema + ",public"
	f.Postgres, err = store.NewPostgres(t.Context(), f.dsn)
	f.check(err)
	t.Cleanup(f.Close)
	h := f.number("insert into hosts(name) values('h') returning hostid")
	f.item = f.number("insert into items(hostid,name,key_) values($1,'item','k') returning itemid", h)
	f.tr = f.number("insert into triggers(description,expression) values('test','1>0') returning triggerid")
	f.sql("insert into functions(triggerid,itemid,name) values($1,$2,'last')", f.tr, f.item)
	f.action = f.number("insert into actions(name) values('a') returning actionid")
	f.op = f.number("insert into action_operations(actionid,op_type,message) values($1,'notify','{EVENT.ID}') returning operationid", f.action)
	return f
}

func (f *fixture) extra() {
	f.sql("insert into action_operations(actionid,op_type) values($1,'notify')", f.action)
	esc := f.number("insert into escalations(name) values('e') returning escalationid")
	f.sql("update actions set escalation_id=$1", esc)
	f.sql("insert into event_correlations(name,group_by,action) values('c','trigger','link')")
}

type crashStore struct{ store.Store }

func (s crashStore) CreateProblem(ctx context.Context, p model.Problem, version int64) (model.Problem, error) {
	pr, err := s.Store.CreateProblem(ctx, p, version)
	if err == nil && pr.EventID > 0 {
		os.Exit(46)
	}
	return pr, err
}

func (f *fixture) ingest(e *trigger.Engine) {
	ctx, cancel := context.WithTimeout(f.Context(), 8*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); f.RunIngestJobs(ctx, e.ProcessItem, zerolog.Nop()) }()
	for f.number("select count(*) from ingest_jobs") != 0 {
		select {
		case <-ctx.Done():
			f.Fatal("ingest timeout")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done
}

func TestAlertEventCrash(t *testing.T) {
	if dsn := os.Getenv("OMNY_CHILD_SCHEMA"); dsn != "" {
		p, err := store.NewPostgres(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		p.RunIngestJobs(ctx, trigger.NewEngine(crashStore{p}, nil, zerolog.Nop()).ProcessItem, zerolog.Nop())
		t.Fatal("no crash")
	}
	f := setup(t)
	f.media()
	f.sql("insert into ingest_jobs(itemid) values($1)", f.item)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAlertEventCrash$")
	cmd.Env = append(os.Environ(), "OMNY_CHILD_SCHEMA="+f.dsn)
	if out, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 46 {
		t.Fatalf("%v %s", err, out)
	}
	t.Log("exit 46, problems/jobs/alerts", f.number("select count(*) from problem"), f.number("select count(*) from ingest_jobs"), f.number("select count(*) from alerts"))

	f.next(false)
	if f.number("select count(*) from alerts") != 1 {
		t.Fatal("after restart 0 alerts")
	}
	r := &recorder{}
	d := New(f.Postgres, zerolog.Nop())
	d.sender = func(model.MediaType) (notification.Sender, error) { return r, nil }
	d.processPending(t.Context())
	if len(r.bodies) != 1 || r.bodies[0] != fmt.Sprint(f.number("select eventid from problem")) {
		t.Fatal(r.bodies)
	}
}

func (f *fixture) next(wantErr bool) {
	f.Helper()
	ok, err := alerting.ProcessNext(f.Context(), f.Postgres, zerolog.Nop())
	if !ok || (err != nil) != wantErr {
		f.Fatalf("claimed %v err %v", ok, err)
	}
}

func (f *fixture) createProblem(ctx context.Context, pr model.Problem) (model.Problem, error) {
	state, err := f.GetTriggerState(ctx, pr.ObjectID)
	if err != nil {
		return model.Problem{}, err
	}
	return f.CreateProblem(ctx, pr, state.Version)
}

func (f *fixture) open(tr uint64) uint64 {
	p, err := f.createProblem(f.Context(), model.Problem{ObjectID: tr, Clock: time.Now().Unix(), Name: "opening"})
	f.check(err)
	if p.EventID == 0 {
		f.Fatal("duplicate")
	}
	return p.EventID
}

func (f *fixture) expect(q string, args ...any) {
	f.Helper()
	var ok bool
	f.check(f.db.QueryRow(f.Context(), q, args...).Scan(&ok))
	if !ok {
		f.Fatalf("expected %s %v", q, args)
	}
}

func (f *fixture) retry() {
	f.sql("update alert_event_jobs set available_at=now() where finished_at is null")
	f.next(false)
}

func (f *fixture) inject(table, condition string) {
	f.sql("create or replace function fault() returns trigger language plpgsql as $$begin raise exception 'test failure';end$$")
	f.sql("create trigger fail before insert on " + table + " for each row when (" + condition + ") execute function fault()")
}

func TestAlertEventRollback(t *testing.T) {
	f := setup(t)
	f.inject("alert_event_jobs", "true")
	if _, err := f.createProblem(t.Context(), model.Problem{ObjectID: f.tr}); err == nil {
		t.Fatal("expected failure")
	}
	f.expect("select not exists(select from problem) and not exists(select from events) and not exists(select from alert_event_jobs)")
	f.expect("select opening_version=0 from triggers where triggerid=$1", f.tr)
	f.sql("drop trigger fail on alert_event_jobs")
	out, err := f.CommitSamples(t.Context(), []store.Sample{{Value: model.HistoryValue{ItemID: f.item, Value: "1", Clock: time.Now().Unix()}}})
	f.check(err)
	if len(out) != 1 || out[0].Status != "stored" {
		t.Fatal(out)
	}
	f.expect("select count(*)=1 from ingest_jobs")
	e := trigger.NewEngine(f.Postgres, nil, zerolog.Nop())
	calls := map[string]int{}
	e.SetBroadcast(func(k string, _ any) { calls[k]++ })
	f.ingest(e)
	f.check(e.ProcessItem(t.Context(), f.item))
	if calls["events"] != 1 || calls["problems"] != 1 {
		t.Fatal(calls)
	}
	f.expect("select count(*)=1 from events join problem using(eventid) join alert_event_jobs using(eventid)")
}

func TestAlertEventRootReplay(t *testing.T) {
	f := setup(t)
	f.extra()
	id := f.open(f.tr)
	f.inject("alerts", fmt.Sprintf("new.dedupe_key='%d:%d:%d'", id, f.action, f.op+1))
	f.next(true)
	f.expect("select count(*)=2 and count(escalation_id)=1 from alerts")
	f.expect("select planned and attempt=1 and available_at>now() and last_error='enqueue' from alert_event_jobs")
	f.sql("update alerts set status=1,retries=2 where escalation_id is null")
	f.sql("insert into alert_deliveries(alertid,attempt,status) select alertid,2,1 from alerts where status=1")
	f.sql("create temporary table original as select * from alerts")
	f.sql("update actions set status=1")
	f.sql("drop trigger fail on alerts")
	f.retry()
	f.expect("select count(*)=3 and count(distinct dedupe_key)=3 from alerts")
	f.expect("select count(*)=2 from original join alerts using(alertid,idempotency_key,status,retries)")
	f.expect("select count(*)=1 from alert_deliveries")
	f.expect("select count(*)=0 from event_correlation_links")
	f.expect("select root_eventid=$1 from correlation_state", id)
	f.expect("select outcome='queued' from alert_event_jobs")
	if ok, err := alerting.ProcessNext(t.Context(), f.Postgres, zerolog.Nop()); ok || err != nil {
		t.Fatal(ok, err)
	}
}

type interrupted struct {
	*store.Postgres
	after bool
}

func (s interrupted) EnqueueAlert(ctx context.Context, j store.AlertJob, key string) (bool, error) {
	if s.after {
		if _, err := s.Postgres.EnqueueAlert(ctx, j, key); err != nil {
			return false, err
		}
	}
	return false, context.DeadlineExceeded
}

func TestAlertEventTimeout(t *testing.T) {
	f := setup(t)
	for _, after := range []bool{false, true} {
		id := f.open(f.tr)
		_, err := alerting.ProcessNext(t.Context(), interrupted{f.Postgres, after}, zerolog.Nop())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if !after {
			f.expect("select available_at>now() and last_error='enqueue_timeout' from alert_event_jobs where eventid=$1", id)
			f.expect("select count(*)=0 from alerts")
			f.retry()
		}
		f.expect("select count(*)=1 from alerts where eventid=$1", id)
		f.expect("select outcome='queued' and last_error='' from alert_event_jobs where eventid=$1", id)
		f.check(f.CloseProblem(t.Context(), f.tr, time.Now().Unix()))
		f.next(false) // Process the separate recovery job.
	}
}

func TestAlertEventEscalation(t *testing.T) {
	f := setup(t)
	f.extra()
	id := f.open(f.tr)
	f.inject("alerts", "new.escalation_id is not null")
	f.next(true)
	f.expect("select count(*)=2 and count(escalation_id)=0 from alerts")
	f.sql("drop trigger fail on alerts")
	f.sql("insert into alerts(eventid,actionid,dedupe_key) select eventid,$1,dedupe_key from alert_event_operations", f.action)
	f.sql("update alert_event_jobs set available_at=now()")
	f.next(true)
	f.expect("select last_error='enqueue_conflict' from alert_event_jobs")
	f.sql("delete from alerts where dedupe_key like '%:esc:%'")
	f.sql("insert into alerts(eventid,actionid,dedupe_key,escalation_id,subject,message,status,idempotency_key) select eventid,$1,dedupe_key,escalation_id,'opening','opening',1,'preserved' from alert_event_operations", f.action)
	f.retry()
	f.expect("select count(*)=3 and count(*) filter(where status=1 and idempotency_key='preserved')=1 from alerts where eventid=$1", id)
}

func TestAlertEventConcurrent(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	other, err := store.NewPostgres(ctx, f.dsn+"&pool_max_conns=1")
	f.check(err)
	defer other.Close()
	start := make(chan struct{})
	ids := make(chan uint64, 2)
	for _, db := range []*store.Postgres{f.Postgres, other} {
		go func() {
			<-start
			p, e := db.CreateProblem(ctx, model.Problem{ObjectID: f.tr}, 0)
			if e != nil {
				t.Error(e)
			}
			ids <- p.EventID
		}()
	}
	close(start)
	if (<-ids == 0) == (<-ids == 0) {
		t.Fatal("expected single opening")
	}
	j, err := f.ClaimAlertJob(ctx)
	f.check(err)
	if _, err = other.ClaimAlertJob(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	f.sql("update alert_event_jobs set lease_until=now()")
	current, err := other.ClaimAlertJob(ctx)
	f.check(err)
	if _, err = f.PlanAlertJob(ctx, j, alerting.PlanOpening); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	if err = f.RetryAlertJob(ctx, j, "stale", time.Second); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	keys, err := other.PlanAlertJob(ctx, current, alerting.PlanOpening)
	f.check(err)
	if _, err = f.EnqueueAlert(ctx, j, keys[0]); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	_, err = other.EnqueueAlert(ctx, current, keys[0])
	f.check(err)
	f.expect("select attempt=2 and outcome='queued' from alert_event_jobs")
	f.expect("select count(*)=1 from alerts")
	if other.PoolStats().Acquired != 0 {
		t.Fatal(other.PoolStats())
	}
}

type recorder struct {
	mu     sync.Mutex
	bodies []string
}

func (r *recorder) Send(_ context.Context, m notification.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bodies = append(r.bodies, m.Body)
	return nil
}

func (f *fixture) media() uint64 {
	mt := f.number("insert into media_types(name,type) values('local','webhook') returning mediatypeid")
	f.sql("update action_operations set mediatypeid=$1", mt)
	return mt
}

func TestAlertEventRecoveryRace(t *testing.T) {
	f := setup(t)
	f.extra()
	mt := f.media()
	f.sql("insert into escalation_steps(escalationid,step,mediatypeid,message,severity) select escalation_id,1,$1,'step',5 from actions", mt)
	a := f.open(f.tr)
	f.inject("alerts", fmt.Sprintf("new.dedupe_key='%d:%d:%d'", a, f.action, f.op+1))
	f.next(true)
	f.sql("drop trigger fail on alerts")
	ctx := t.Context()
	var batch []store.Delivery
	for range 2 {
		d, err := f.ClaimDelivery(ctx, time.Minute)
		f.check(err)
		batch = append(batch, d)
	}
	if len(batch) != 2 {
		t.Fatal(len(batch))
	}
	r := &recorder{}
	d := New(f.Postgres, zerolog.Nop())
	ready, release := make(chan struct{}, 2), make(chan struct{})
	d.sender = func(model.MediaType) (notification.Sender, error) { ready <- struct{}{}; <-release; return r, nil }
	var wg sync.WaitGroup
	for _, al := range batch {
		wg.Go(func() { d.deliver(ctx, al, time.Now()) })
	}
	for range batch {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			close(release)
			wg.Wait()
			t.Fatal("sender not reached")
		}
	}
	f.check(f.CloseProblem(ctx, f.tr, time.Now().Unix()))
	f.next(false) // Process the separate recovery job.
	b := f.open(f.tr)
	close(release)
	wg.Wait()
	f.expect("select bool_and(severity=0) from problem where eventid in ($1,$2)", a, b)
	f.sql("update alert_event_jobs set available_at=now() where eventid=$1", a)
	f.next(false)
	f.next(false)
	f.expect("select outcome='closed' from alert_event_jobs where eventid=$1", a)
	f.expect("select count(*)=2 and bool_and(status=3) from alerts where eventid=$1", a)
	if len(r.bodies) != 0 {
		t.Fatal(r.bodies)
	}
	d.sender = func(model.MediaType) (notification.Sender, error) { return r, nil }
	d.processPending(ctx)
	if len(r.bodies) != 3 || !slices.Contains(r.bodies, fmt.Sprint(b)) || !slices.Contains(r.bodies, "step") {
		t.Fatal(r.bodies)
	}
	f.expect("select severity=5 from problem where eventid=$1", b)
	f.sql("insert into alerts(eventid,actionid,dedupe_key,mediatypeid,message) values ($1,$2,'recovery:1',$3,'restored')", a, f.action, mt)
	d.processPending(ctx)
	if !slices.Contains(r.bodies, "restored") {
		t.Fatal("recovery blocked")
	}
	t.Log("closed", a, "received", r.bodies)
}

// CloseProblem is a fixture convenience for tests that operate on the current opening.
func (f *fixture) CloseProblem(ctx context.Context, tr uint64, clock int64) error {
	state, err := f.GetTriggerState(ctx, tr)
	if err != nil {
		return err
	}
	r, err := f.RecoverProblem(ctx, tr, state.OpeningID, clock)
	if err == nil {
		f.expect("select count(*)=1 from alert_event_jobs where eventid=$1 and recovery_of=$2 and finished_at is null", r, state.OpeningID)
	}
	return err
}
