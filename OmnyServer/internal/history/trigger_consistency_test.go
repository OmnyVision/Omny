package history

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/lld"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/trigger"
)

func TestIS47ClockRollback(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 123)
	a := s.timed("{demo:a.nodata(5m)}=1", &now)
	s.write(s.point("once", 123, "7"))
	s.due(a, 1)
	var published int
	publish := func(string, any) { published++ }
	a.SetBroadcast(publish)
	for cycle := range 2 {
		now = now.Add(5 * time.Minute)
		s.due(a, 1)
		b := trigger.NewEngine(s.connect(), nil, zerolog.Nop())
		b.SetBroadcast(publish)
		b.SetClock(func() time.Time { return now.Add(-time.Millisecond) })
		s.check(b.ProcessItem(s.ctx, 1))
		s.due(a, 0)
		s.expect("select count(*)=1 from problem where r_eventid is null")
		s.expect("select count(*)=$1 from events", cycle*2+1)
		s.expect("select count(*)=$1 from alert_event_jobs", cycle*2+1)
		s.expect("select evaluated_clock=$1 and evaluated_ns=123 and due_clock is null from trigger_schedule", now.Unix())
		if published != cycle*4+2 {
			t.Fatal(published)
		}
		// Even a slower replica must re-read data committed at the same T.
		s.clock = now.Unix()
		s.write(s.point([]string{"fresh", "another"}[cycle], 123, "8"))
		s.check(b.ProcessItem(s.ctx, 1))
		s.check(a.ProcessItem(s.ctx, 1))
		s.expect("select count(*)=$1 from problem p join alert_event_jobs j on j.eventid=p.r_eventid and j.recovery_of=p.eventid", cycle+1)
		s.expect("select count(*)=$1 from events", cycle*2+2)
		if published != cycle*4+4 {
			t.Fatal(published)
		}
		b.SetClock(func() time.Time { return now })
		a = b
	}
}

func TestIS47DeadlineProgress(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 0)
	e := s.timed("{demo:a.nodata(5m)}=1", &now)
	s.timed("{demo:b.nodata(5m)}=1", &now)
	delayFirstTrigger(s)
	n, err := e.ProcessDue(s.ctx)
	if n != 2 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(n, err)
	}
	s.expect("select count(*)=1 and min(objectid)=2 from events")
	s.expect("select count(*)=1 from alert_event_jobs")
	s.expect("select failures=1 and reason='deadline' and due_clock>$1 from trigger_schedule where triggerid=1", s.clock)
	s.exec("drop trigger slow_event on events;drop trigger slow_problem on problem")
	now = now.Add(time.Minute)
	s.due(e, 1)
	s.due(e, 0)
	s.expect("select count(*)=2 and count(distinct objectid)=2 from problem")
	s.expect("select count(*)=2 from alert_event_jobs")
}

func TestIS47DiscoveryIdentity(t *testing.T) {
	s := newSeries(t)
	s.exec(`insert into history_text(itemid,clock,ns,value) values (1,$1,0,'[{"{#KEY}":"b"}]')`, s.clock)
	r, err := s.pg.CreateLLDRule(s.ctx, model.LLDRule{HostID: 1, Name: "test", Key: "a", Delay: "60s"})
	s.check(err)
	p := model.TriggerPrototype{LLDRuleID: r.LLDRuleID, Name: "lost {#KEY}", Expression: "{demo:{#KEY}.nodata(5m)}=1"}
	_, err = s.pg.CreateTriggerPrototype(s.ctx, p)
	s.check(err)
	d := lld.NewEngine(s.pg)
	peer := lld.NewEngine(s.connect())
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, worker := range []*lld.Engine{d, peer} {
		go func() { <-start; _, err := worker.Run(s.ctx, r); done <- err }()
	}
	close(start)
	s.check(<-done)
	s.check(<-done)
	var originalID uint64
	s.check(s.db.QueryRow(s.ctx, "select triggerid from triggers").Scan(&originalID))
	e := trigger.NewEngine(s.connect(), nil, zerolog.Nop())
	s.due(e, 1)
	for range 2 {
		_, err = d.Run(s.ctx, r)
		s.check(err)
	}
	s.due(e, 0)
	s.expect("select count(*)=1 and min(triggerid)=$1 from triggers", originalID)
	s.expect("select count(*)=1 from problem where r_eventid is null")
	s.expect("select count(*)=1 from alert_event_jobs")
	s.exec("update trigger_prototypes set expression='{demo:{#KEY}.nodata(1m)}=1'")
	_, err = d.Run(s.ctx, r)
	s.check(err)
	s.due(e, 1)
	s.expect("select count(*)=1 and min(functionid)=1 from functions")
	s.expect("select count(*)=1 from events")
	s.exec("insert into history(itemid,clock,ns,value)values(2,$1,0,1)", time.Now().Unix()-1)
	s.check(e.ProcessItem(s.ctx, 2))
	s.expect("select count(*)=1 from problem p join alert_event_jobs j on j.eventid=p.r_eventid and j.recovery_of=p.eventid")
	s.expect("select count(*)=2 from events")
	s.exec(`insert into history_text(itemid,clock,ns,value) values (1,$1,0,'[{"{#KEY}":"b"},{"{#KEY}":"c"}]')`, s.clock+10)
	_, err = s.pg.CreateTriggerPrototype(s.ctx, p)
	s.check(err)
	_, err = s.pg.CreateTrigger(s.ctx, model.Trigger{Description: "lost b", Expression: "{demo:b.nodata(5m)}=1"})
	s.check(err)
	_, err = peer.Run(s.ctx, r)
	s.check(err)
	s.expect("select count(*)=5 and count(discovery_objectid)=4 and count(distinct discovery_objectid)=2 and count(distinct discovery_prototypeid)=2 from triggers")
}

func TestIS47SampleTies(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 123)
	e := s.timed("{demo:a.max(#1)}=9 and {demo:a.sum(#2)}=18 and {demo:a.count(#3)}=3", &now)
	for _, order := range [][]int{{9, 2}, {2, 9}} {
		var points []trigger.HistoryPoint
		for _, v := range order {
			points = append(points, trigger.HistoryPoint{Clock: s.clock, NS: 123, Value: float64(v)})
		}
		check := func(fn, arg string, want float64) {
			t.Helper()
			before := slices.Clone(points)
			got, err := trigger.ApplyFunctionAt(fn, []string{arg}, points, now)
			s.check(err)
			if got != want || !slices.Equal(points, before) {
				t.Fatal(fn, got, points)
			}
		}
		check("max", "#1", 9)
		points = append(points, trigger.HistoryPoint{Clock: s.clock, NS: 123, Value: 9})
		check("sum", "#2", 18)
		check("count", "#3", 3)
	}
	s.exec("insert into history(itemid,clock,ns,value) values(1,$1,123,9),(1,$1,123,2)", s.clock)
	s.exec("insert into history_uint(itemid,clock,ns,value) values(1,$1,123,9)", s.clock)
	s.due(e, 1)
	s.expect("select count(*)=1 from problem")
}

func delayFirstTrigger(s *series) {
	s.exec(`create function slow_first() returns trigger language plpgsql as $$
 begin if new.objectid=1 then perform pg_sleep(2.7); end if; return new; end $$;
 create trigger slow_event before insert on events for each row execute function slow_first();
 create trigger slow_problem before insert on problem for each row execute function slow_first();`)
}

func TestIS47DeadlineSuperseded(t *testing.T) {
	s := newSeries(t)
	now := time.Unix(s.clock, 0)
	slow := s.timed("{demo:a.nodata(5m)}=1", &now)
	peer := trigger.NewEngine(s.connect(), nil, zerolog.Nop())
	peer.SetClock(func() time.Time { return now })
	delayFirstTrigger(s)
	// Cancel the parent after the claim. A shutdown must not write a retry.
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	calls := 0
	slow.SetClock(func() time.Time {
		calls++
		if calls == 2 {
			cancel()
		}
		return now
	})
	if _, err := slow.ProcessDue(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.expect("select failures=0 and due_clock=0 from trigger_schedule")
	// On the timeout retry clock, let another connection move the deadline
	// after rollback but before the compensating UPDATE.
	calls = 0
	slow.SetClock(func() time.Time {
		calls++
		if calls == 3 {
			s.write(s.point("fresh", 0, "1"))
			s.check(peer.ProcessItem(s.ctx, 1))
		}
		return now
	})
	if _, err := slow.ProcessDue(s.ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	s.expect("select failures=0 and due_clock=$1 from trigger_schedule", s.clock+300)
	s.expect("select not exists(select from events) and not exists(select from alert_event_jobs)")
}
