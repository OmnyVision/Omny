package history

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

func (s *series) timed(expr string, at *time.Time) *trigger.Engine {
	_, err := s.pg.CreateTrigger(s.ctx, model.Trigger{Expression: expr, Description: "timed"})
	s.check(err)
	e := trigger.NewEngine(s.pg, nil, zerolog.Nop())
	e.SetClock(func() time.Time { return *at })
	return e
}

func (s *series) due(e *trigger.Engine, want int) {
	s.Helper()
	n, err := e.ProcessDue(s.ctx)
	s.check(err)
	if n != want {
		s.Fatalf("processed %d, want %d", n, want)
	}
}

func TestIS47RaceDeadline(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 123)
	e := s.timed("{demo:a.nodata(5m)}=1", &now)
	peer := trigger.NewEngine(s.connect(), nil, zerolog.Nop())
	var broadcasts atomic.Int32
	for _, worker := range []*trigger.Engine{e, peer} {
		worker.SetClock(func() time.Time { return now })
		worker.SetBroadcast(func(string, any) { broadcasts.Add(1) })
	}
	// A stale candidate sees an empty history. Finish ingest before
	// allowing it to acquire ownership, even with no cache or NATS.
	ready, resume := make(chan struct{}), make(chan struct{})
	done := make(chan error, 2)
	go func() {
		stale, err := s.pg.ListTriggersByItem(s.ctx, 1)
		if err == nil {
			_, err = s.pg.QueryHistory(s.ctx, []uint64{1}, s.clock-300, s.clock)
		}
		close(ready)
		select {
		case <-resume:
		case <-s.ctx.Done():
			return
		}
		if err == nil && len(stale) == 1 {
			_, err = s.pg.CheckTrigger(s.ctx, stale[0].TriggerID, func() time.Time { return now })
		} else if err == nil {
			err = errors.New("missing candidate")
		}
		done <- err
	}()
	<-ready
	s.write(s.point("fresh", 123, "7"))
	s.check(peer.ProcessItem(s.ctx, 1))
	close(resume)
	s.check(<-done)
	s.expect("select not exists(select from events) and not exists(select from alert_event_jobs)")
	now = now.Add(time.Minute)
	s.clock = now.Unix()
	s.write(s.point("extend", 123, "8"))
	s.check(e.ProcessItem(s.ctx, 1))
	now = now.Add(4 * time.Minute)
	s.due(peer, 0)
	now = now.Add(time.Minute - time.Nanosecond)
	s.due(e, 0)
	now = now.Add(time.Nanosecond)
	start := make(chan struct{})
	for _, w := range []*trigger.Engine{peer, e} {
		go func() { <-start; _, err := w.ProcessDue(s.ctx); done <- err }()
	}
	close(start)
	s.check(<-done)
	s.check(<-done)
	now = now.Add(time.Nanosecond)
	s.due(peer, 0)
	state, err := s.pg.GetTriggerState(s.ctx, 1)
	s.check(err)
	if state.OpeningID == 0 {
		t.Fatal("missed deadline")
	}
	s.write(s.point("late", 122, "9"))
	s.check(e.ProcessItem(s.ctx, 1))
	s.expect("select count(*)=1 from problem where r_eventid is null")
	s.clock = now.Unix()
	for range 2 {
		s.write(s.point("return", 124, "2"))
		s.check(peer.ProcessItem(s.ctx, 1))
	}
	s.expect("select count(*)=2 from events")
	s.expect("select count(*)=2 and min(ns)=123 and max(ns)=124 from events")
	s.expect("select count(*)=2 from alert_event_jobs")
	s.expect("select count(*)=1 from problem p join alert_event_jobs j on j.eventid=p.r_eventid and j.recovery_of=p.eventid")
	if broadcasts.Load() != 4 {
		t.Fatal(broadcasts.Load())
	}
	now = now.Add(time.Hour)
	s.due(e, 1)
	id, err := s.pg.RecoverProblem(s.ctx, 1, state.OpeningID, now.Unix())
	s.check(err)
	if id != 0 {
		t.Fatal("redirected stale close")
	}
	s.expect("select count(*)=3 from events")
	s.expect("select count(*)=1 from problem where r_eventid is null")
	s.due(peer, 0)
}

func TestIS47Presence(t *testing.T) {
	s := newSeries(t)
	at := time.Unix(s.clock, 100)
	e := s.timed("{demo:a.nodata(2h)}>0", &at)
	for _, table := range []string{"history", "history_uint", "history_str", "history_text", "history_log"} {
		value := "0"
		if table == "history_str" || table == "history_log" {
			value = "'alive'"
		} else if table == "history_text" {
			value = "''"
		}
		s.exec("insert into "+table+"(itemid,clock,ns,value)values(1,$1,101,"+value+")", at.Unix()-7200)
		s.check(e.ProcessItem(s.ctx, 1))
		s.expect("select due_clock=$1 and due_ns=101 from trigger_schedule", at.Unix())
		s.exec("delete from " + table)
	}
	s.expect("select count(*)=0 from events")
	s.exec("insert into history_log(itemid,clock,ns,value,timestamp)values (1,$1,100,'old',$2),(1,$2,101,'next',0)", s.clock-7200, s.clock)
	s.check(e.ProcessItem(s.ctx, 1))
	s.expect("select count(*)=1 from events")
	at = at.Add(time.Nanosecond)
	s.due(e, 1)
	s.expect("select count(*)=2 from events")
	at = at.Add(24 * time.Hour)
	s.due(e, 1)
	s.due(e, 0)
	s.expect("select count(*)=3 from events")
}

func TestIS47MixedWindows(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 500)
	s.exec("insert into history(itemid,clock,ns,value) values (1,$1,500,40),(1,$1,501,2),(1,$2,500,1),(2,$2,500,1)", s.clock-300, s.clock)
	s.exec("insert into history_uint(itemid,clock,ns,value) values(1,$1,123,100),(1,$1,123,101)", s.clock-5400)
	e := s.timed("{demo:a.avg(5m)}>1 or ({demo:b.nodata(1m)}=1 and {demo:a.count(2h)}=5)", &now)
	s.due(e, 1)
	s.expect("select count(*)=2 from functions")
	s.expect("select due_clock=$1 and due_ns=501 from trigger_schedule", s.clock)
	now = now.Add(time.Nanosecond)
	s.due(e, 1)
	s.expect("select count(*)=2 from events")
	s.expect("select due_clock=$1 and due_ns=500 from trigger_schedule", s.clock+60)
	now = now.Add(time.Minute)
	s.due(e, 1)
	s.expect("select count(*)=3 from events")
	s.exec("update triggers set expression='{demo:a.max(#4)}=101 and {demo:a.count(#8)}=5'")
	s.due(e, 1)
	s.expect("select due_clock is null from trigger_schedule")
	s.expect("select count(*)=3 from events")
	s.exec("update triggers set expression='{demo:a.nodata()}=1'")
	s.due(e, 1)
	now = time.Unix(s.clock+3600, 999999999)
	s.due(e, 0)
	now = now.Add(time.Nanosecond)
	s.due(e, 1)
	s.expect("select count(*)=5 from events")
}

func TestIS47Failure(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 0)
	e := s.timed("{demo:a.nodata(5m)}=1", &now)
	var sent int
	e.SetBroadcast(func(string, any) { sent++ })
	for i := 0; i < 2; i++ {
		if i == 1 {
			s.write(s.point("new", 0, "1"))
			s.exec("update trigger_schedule set due_clock=0")
		}
		// Renaming the relation would let search_path fall back to public
		// after another package has migrated the shared test database.
		s.exec("alter table history_str rename column ns to unavailable_ns")
		var pgErr *pgconn.PgError
		if _, err := e.ProcessDue(s.ctx); !errors.As(err, &pgErr) || pgErr.Code != "42703" {
			t.Fatalf("expected undefined column from presence query, got %v", err)
		}
		s.expect("select failures=1 and reason='retry' from trigger_schedule")
		s.expect("select count(*)=$1 from events", i)
		s.expect("select count(*)=$1 from alert_event_jobs", i)
		if sent != 2*i {
			t.Fatal(sent)
		}
		s.exec("alter table history_str rename column unavailable_ns to ns")
		now = now.Add(3 * time.Second)
		s.due(e, 1)
	}
	s.expect("select count(*)=2 from events")
	s.exec("update triggers set expression='{demo:a.nodata(0m)}=1'")
	s.due(e, 1)
	s.due(e, 0)
	s.expect("select reason='invalid_rule' from trigger_schedule")
	s.exec("update triggers set expression='{demo:missing.nodata(1m)}=1'")
	s.due(e, 1)
	s.expect("select reason='missing_item' from trigger_schedule")
	s.exec("update triggers set status=1")
	s.due(e, 0)
	s.exec("update triggers set status=0,expression='{demo:b.nodata(1m)}=1'")
	s.due(e, 1)
	s.expect("select count(*)=1 and min(itemid)=2 from functions")
	s.exec("delete from triggers")
	s.expect("select count(*)=0 from trigger_schedule")
}

func TestIS47Crash(t *testing.T) {
	if phase := os.Getenv("OMNY_TRIGGER_CHILD"); phase != "" {
		p, err := store.NewPostgres(t.Context(), os.Getenv("OMNY_TRIGGER_FIXTURE"))
		if err != nil {
			t.Fatal(err)
		}
		e := trigger.NewEngine(p, nil, zerolog.Nop())
		n := 0
		e.SetClock(func() time.Time {
			n++
			if n == 2 && phase == "claimed" {
				os.Exit(41)
			}
			return time.Now()
		})
		e.SetBroadcast(func(string, any) { os.Exit(42) })
		_, err = e.ProcessDue(t.Context())
		t.Fatal(err)
	}
	s := newSeries(t)
	at := time.Now()
	s.timed("{demo:a.nodata(5m)}=1", &at)
	for i, phase := range []string{"claimed", "committed"} {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIS47Crash$")
		cmd.Env = append(os.Environ(), "OMNY_TRIGGER_CHILD="+phase, "OMNY_TRIGGER_FIXTURE="+s.dsn)
		err := cmd.Run()
		cancel()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 41+i {
			t.Fatal(err)
		}
		s.expect("select count(*)=$1 from events", i)
		s.expect("select count(*)=$1 from alert_event_jobs", i)
	}
	peer := trigger.NewEngine(s.connect(), nil, zerolog.Nop())
	s.due(peer, 0)
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	go func() { defer close(done); peer.Run(ctx) }()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("worker leaked")
	}
}

func TestIS47DependentTime(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=4;
 update items set preprocessing='[{"type":9,"params":"30"}]' where itemid=2`)
	now := time.Unix(s.clock+20, 50)
	e := s.timed("{demo:c.nodata(10s)}=1", &now)
	for i, id := range []string{"old", "drop", "fresh"} {
		a := s.point(id, 50, "valid")
		a.Value.ValueType = model.ValueTypeText
		a.Value.Clock += []int64{0, 15, 30}[i]
		if i == 2 {
			now = now.Add(10 * time.Second)
			s.pg = s.connect()
			e = trigger.NewEngine(s.pg, nil, zerolog.Nop())
			e.SetClock(func() time.Time { return now })
		}
		s.write(a)
		s.write(a)
		s.drain()
		s.check(e.ProcessItem(s.ctx, 3))
		if i < 2 {
			s.expect("select count(*)=1 from problem where r_eventid is null")
		}
	}
	s.expect("select count(*)=2 and min(clock)=$1 and max(clock)=$1::bigint+30 and bool_and(ns=50) from history_text where itemid=3", s.clock)
	s.expect("select count(*)=1 from dependent_work where outcome='dropped'")
	s.expect("select count(*)=2 from events")
	s.expect("select count(*)=1 from problem where r_eventid is not null")
}

func TestIS47RaceWriter(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 0)
	e := s.timed("{demo:b.nodata(1m)}=1 and {demo:a.nodata(1m)}=1", &now)
	tx, err := s.db.Begin(s.ctx)
	s.check(err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(s.ctx, "select itemid from items where itemid in (1,2) order by itemid for share")
	s.check(err)
	_, err = tx.Exec(s.ctx, "insert into history(itemid,clock,ns,value)values(1,$1,0,1)", s.clock)
	s.check(err)
	done := make(chan error, 1)
	go func() { _, err := e.ProcessDue(s.ctx); done <- err }()
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	for {
		var blocked bool
		s.check(tx.QueryRow(ctx, "select exists(select from pg_stat_activity where pg_backend_pid()=any(pg_blocking_pids(pid)))").Scan(&blocked))
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("reader did not wait: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	s.check(tx.Commit(s.ctx))
	s.check(<-done)
	s.expect("select not exists(select from events) and not exists(select from alert_event_jobs)")
	s.expect("select due_clock=$1 from trigger_schedule", s.clock+60)
}

func TestIS47Bindings(t *testing.T) {
	s := newSeries(t)
	s.exec(`insert into hosts(name) values('second');
 insert into items(hostid,name,key_)values(2,'remote','key');
 insert into templates(name)values('prototype');
 insert into triggers(description,expression,templateid)values('template','{demo:a.nodata(1m)}=1',1)`)
	now := time.Unix(s.clock, 0)
	e := s.timed("{second:key.nodata(1m)}=1 and {demo:a.nodata(1m)}=1", &now)
	s.exec("delete from functions where itemid=1")
	s.due(e, 1)
	s.expect("select count(*)=2 from functions")
	s.expect("select count(*)=1 and min(hostid)=2 from problem_hosts")
	s.exec("update hosts set status=1 where hostid=2")
	s.due(e, 1)
	s.expect("select reason='disabled_item' from trigger_schedule")
	s.exec("update hosts set status=0 where hostid=2")
	s.due(e, 1)
	s.exec("delete from items where itemid=4")
	s.due(e, 1)
	s.expect("select reason='missing_item' from trigger_schedule")
	s.exec("insert into items(hostid,name,key_)values(2,'remote','key')")
	now = now.Add(time.Minute)
	s.due(e, 1)
	s.expect("select count(*)=2 and max(itemid)=5 from functions")
	s.expect("select count(*)=1 from events")
	s.expect("select count(*)=1 and min(hostid)=2 from problem_hosts")
}

func TestIS47AtomicTransition(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 50)
	e := s.timed("{demo:a.nodata(1m)}=1", &now)
	s.exec("alter table alert_event_jobs add constraint fail check(false) not valid")
	if _, err := e.ProcessDue(s.ctx); err == nil {
		t.Fatal("failed job was acknowledged")
	}
	s.expect(`select not exists(select from events) and not exists(select from problem)
 and not exists(select from problem_hosts) and (select opening_version=0 from triggers)
 and (select failures=1 from trigger_schedule)`)
	s.exec("alter table alert_event_jobs drop constraint fail")
	now = now.Add(3 * time.Second)
	s.due(e, 1)
	tr, err := s.pg.GetTrigger(s.ctx, 1)
	s.check(err)
	tr.Expression = "{demo:b.nodata(5m)}=1"
	s.check(s.pg.UpdateTrigger(s.ctx, tr))
	s.expect("select count(*)=1 and min(itemid)=2 from functions")
	tr.Expression = "{demo:unknown.nodata(5m)}=1"
	if err := s.pg.UpdateTrigger(s.ctx, tr); !errors.Is(err, store.ErrTriggerConfig) {
		t.Fatal(err)
	}
	s.expect("select expression='{demo:b.nodata(5m)}=1' from triggers")
	s.due(e, 1)
	s.expect("select count(*)=1 from events")
	s.check(s.pg.DeleteTrigger(s.ctx, 1))
	s.expect("select not exists(select from functions) and not exists(select from trigger_schedule)")
}
