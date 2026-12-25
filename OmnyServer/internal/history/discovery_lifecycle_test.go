package history

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/lld"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

type diskDiscovery struct {
	*series
	rule   model.LLDRule
	now    time.Time
	worker *trigger.Engine
}

func newDiskDiscovery(t *testing.T) *diskDiscovery {
	s := newSeries(t)
	r := s.createDiskRule()
	d := &diskDiscovery{series: s, rule: r, now: time.Now().Truncate(time.Second)}
	d.worker = d.replica()
	d.discover("A", lld.NewEngine(s.pg))
	return d
}

func (d *diskDiscovery) replica() *trigger.Engine {
	e := trigger.NewEngine(d.connect(), nil, zerolog.Nop())
	e.SetClock(func() time.Time { return d.now })
	return e
}

func (d *diskDiscovery) discover(serial string, e *lld.Engine) {
	body := "[]"
	if serial != "" {
		body = `[{"{#DEV}":"sda","{#SERIAL}":"` + serial + `"}]`
	}
	d.exec("insert into history_text(itemid,clock,ns,value)values(1,$1,0,$2)", d.now.Unix(), body)
	e.SetClock(func() time.Time { return d.now })
	_, err := e.Run(d.ctx, d.rule)
	d.check(err)
}

func (d *diskDiscovery) expire() {
	d.now = d.now.Add(2 * time.Second)
	d.discover("", lld.NewEngine(d.pg))
	d.expect("select state='stale' from discovered_objects")
	d.expect("select count(*)=1 from functions where triggerid=1")
	d.now = d.now.Add(20 * time.Second)
	d.discover("", lld.NewEngine(d.pg))
	d.expect("select state='removed' from discovered_objects")
	d.expect("select not exists(select from items where key_='disk[sda]')")
	d.exec("update trigger_backfill set cursor_id=0,last_id=1")
	d.check(d.pg.SeedTriggers(d.ctx))
	d.expect("select not exists(select from trigger_schedule where triggerid=1) and not exists(select from functions where triggerid=1)")
	d.now = d.now.Add(time.Second)
	d.worker = d.replica()
}

func (d *diskDiscovery) pulse() uint64 {
	return d.sendPulse("pulse")
}

func (d *diskDiscovery) sendPulse(sampleID string) uint64 {
	var item uint64
	d.check(d.db.QueryRow(d.ctx, "select itemid from items where key_='disk[sda]'").Scan(&item))
	d.write(LocalSample("test", sampleID, model.HistoryValue{ItemID: item, Clock: d.now.Unix(), Value: "1"}))
	d.expect("select count(*)=1 from history where itemid=$1 and clock=$2", item, d.now.Unix())
	d.expect("select count(*)=1 from ingest_jobs where itemid=$1", item)
	peer := d.connect()
	ctx, cancel := context.WithTimeout(d.ctx, 4*time.Second)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	for _, p := range []*store.Postgres{d.pg, peer} {
		wg.Go(func() { p.RunIngestJobs(ctx, d.worker.ProcessItem, zerolog.Nop()) })
	}
	for {
		var left int
		d.check(d.db.QueryRow(ctx, "select count(*) from ingest_jobs where itemid=$1", item).Scan(&left))
		if left == 0 {
			return item
		}
		select {
		case <-ctx.Done():
			d.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestIS47DiscoveryReuse(t *testing.T) {
	for _, mode := range []string{"healthy", "open"} {
		t.Run(mode, func(t *testing.T) {
			d := newDiskDiscovery(t)
			if mode == "healthy" {
				d.pulse()
			} else {
				_, err := d.pg.CreateTrigger(d.ctx, model.Trigger{Description: "lost A", Expression: "{demo:disk[sda].nodata(5s)}=1"})
				d.check(err)
			}
			_, err := d.worker.ProcessDue(d.ctx)
			d.check(err)
			d.expire()
			_, err = d.worker.ProcessDue(d.ctx)
			d.check(err)
			d.discover("B", lld.NewEngine(d.pg))
			_, err = d.worker.ProcessDue(d.ctx)
			d.check(err)
			d.now = d.now.Add(time.Minute)
			_, err = d.worker.ProcessDue(d.ctx)
			d.check(err)
			d.expect("select count(*)=1 from problem p join triggers t on t.triggerid=p.objectid join discovered_objects o on o.id=t.discovery_objectid where t.description='lost B' and o.state='active' and p.r_eventid is null")
			if mode == "healthy" {
				d.expect("select count(*)=1 from alert_event_jobs")
				d.expect("select count(*)=1 from problem")
				return
			}
			d.pulse()
			d.expect("select count(*)=1 from problem p join problem_hosts h using(eventid) where p.objectid=1 and p.r_eventid is null and h.host_name='demo'")
			d.expect("select count(*)=1 from events where objectid=1")
			d.expect("select not exists(select from functions where triggerid=1)")
			d.expect("select count(*)=1 from problem where objectid=3 and r_eventid is not null")
			d.expect("select count(*)=1 from triggers where triggerid=2 and discovery_objectid is null and status=0")
			d.expect("select count(*)=1 from alert_event_jobs j join problem p using(eventid) where p.objectid=1")
		})
	}
}

// Run real ingestion between item creation and the transaction that binds it.
type beforeDiskBinding struct {
	*store.Postgres
	before func()
}

func (b beforeDiskBinding) UpsertDiscoveredTrigger(ctx context.Context, id uint64, p model.TriggerPrototype, t model.Trigger) error {
	b.before()
	return b.Postgres.UpsertDiscoveredTrigger(ctx, id, p, t)
}

func TestIS47DiscoveryReturn(t *testing.T) {
	for _, order := range []string{"binding_first", "sample_first"} {
		t.Run(order, func(t *testing.T) {
			d := newDiskDiscovery(t)
			d.due(d.worker, 1)
			d.expire()
			d.due(d.worker, 0)
			var item uint64
			if order == "sample_first" {
				d.discover("A", lld.NewEngine(beforeDiskBinding{d.pg, func() { item = d.pulse() }}))
				d.due(d.replica(), 1)
			} else {
				d.discover("A", lld.NewEngine(d.pg))
				item = d.pulse()
			}
			d.expect("select count(*)=1 from functions where triggerid=1 and itemid=$1", item)
			d.expect("select count(*)=1 from problem p join alert_event_jobs j on j.eventid=p.r_eventid and j.recovery_of=p.eventid where p.objectid=1")
			d.write(LocalSample("test", "pulse", model.HistoryValue{ItemID: item, Clock: d.now.Unix(), Value: "1"}))
			d.expect("select count(*)=1 from history where itemid=$1", item)
			d.expect("select not exists(select from ingest_jobs where itemid=$1)", item)
			d.exec("create temporary table prior as select functionid,s.*,s.xmin::text as version from functions join trigger_schedule s using(triggerid)")
			d.now = d.now.Add(time.Second)
			d.discover("A", lld.NewEngine(d.connect()))
			d.expect("select exists(select functionid,s.*,s.xmin::text from functions join trigger_schedule s using(triggerid) intersect select * from prior)")
			d.check(d.replica().ProcessItem(d.ctx, item))
			d.due(d.worker, 0)
			d.expect("select count(*)=2 from events")
			d.now = d.now.Add(time.Minute)
			d.due(d.worker, 1)
			d.due(d.replica(), 0)
			d.expect("select count(*)=3 from events")
			d.expect("select count(*)=3 from alert_event_jobs")
			d.expect("select count(*)=1 from problem where r_eventid is null")
		})
	}
}

func TestIS47DiscoveryRemovalRace(t *testing.T) {
	d := newDiskDiscovery(t)
	d.now = d.now.Add(2 * time.Second)
	d.discover("", lld.NewEngine(d.pg))
	objects, err := d.pg.ListDiscoveredObjects(d.ctx, d.rule.LLDRuleID)
	d.check(err)
	d.now = d.now.Add(20 * time.Second)
	d.raceClaimedDeadline("UPDATE discovered_objects SET state=%", func(ctx context.Context) error {
		_, err := d.pg.UpdateDiscoveredObjectState(ctx, objects[0], "removed")
		return err
	})
	d.expect("select count(*)=1 from problem where r_eventid is null")
	d.expect("select not exists(select from functions) and not exists(select from trigger_schedule)")
	// A stale ProcessItem candidate cannot resurrect or recover the retired rule.
	_, err = d.pg.CheckTrigger(d.ctx, 1, func() time.Time { return d.now })
	d.check(err)
	d.due(d.replica(), 0)
	d.expect("select count(*)=1 from alert_event_jobs")
}

func TestIS47DiscoveryLinkRepair(t *testing.T) {
	d := newDiskDiscovery(t)
	d.due(d.worker, 1)
	objects, err := d.pg.ListDiscoveredObjects(d.ctx, d.rule.LLDRuleID)
	d.check(err)
	d.exec("delete from functions;insert into functions(triggerid,itemid,name) values(1,2,'nodata')")
	d.now = d.now.Add(time.Second)
	item := d.pulse()
	d.discover("A", lld.NewEngine(d.pg))
	changed, err := d.pg.UpdateDiscoveredObjectState(d.ctx, objects[0], "stale")
	d.check(err)
	if changed {
		t.Fatal("obsolete generation changed the current object")
	}
	d.expect("select count(*)=1 and min(itemid)=$1 from functions", item)
	d.due(d.replica(), 1)
	d.expect("select count(*)=1 from problem where r_eventid is not null")
}

func (d *diskDiscovery) raceClaimedDeadline(pattern string, update func(context.Context) error) {
	d.Helper()
	// The second clock read runs under the claimed trigger and item locks.
	claimed, release := make(chan struct{}), make(chan struct{})
	calls := 0
	d.worker.SetClock(func() time.Time {
		calls++
		if calls == 2 {
			close(claimed)
			select {
			case <-release:
			case <-d.ctx.Done():
			}
		}
		return d.now
	})
	ctx, cancel := context.WithTimeout(d.ctx, 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	defer wg.Wait()
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	checked := make(chan error, 1)
	wg.Go(func() { _, err := d.worker.ProcessDue(ctx); checked <- err })
	select {
	case <-claimed:
	case <-ctx.Done():
		d.Fatal(ctx.Err())
	}
	updated := make(chan error, 1)
	wg.Go(func() { updated <- update(ctx) })
	d.waitForLock(ctx, pattern)
	resume()
	d.check(<-checked)
	d.check(<-updated)
}

func (s *series) createDiskRule() model.LLDRule {
	s.Helper()
	r, err := s.pg.CreateLLDRule(s.ctx, model.LLDRule{HostID: 1, Name: "test", Key: "a", Delay: "10s", GracePeriod: 10})
	s.check(err)
	_, err = s.pg.CreateItemPrototype(s.ctx, model.ItemPrototype{LLDRuleID: r.LLDRuleID, Name: "heartbeat", Key: "disk[{#DEV}]", Type: 2, Delay: "1s", History: "7d", Trends: "30d"})
	s.check(err)
	_, err = s.pg.CreateTriggerPrototype(s.ctx, model.TriggerPrototype{LLDRuleID: r.LLDRuleID, Name: "lost {#SERIAL}", Expression: "{demo:disk[{#DEV}].nodata(5s)}=1"})
	s.check(err)
	return r
}

func (d *diskDiscovery) waitForLock(ctx context.Context, pattern string) {
	d.Helper()
	for {
		var blocked bool
		d.check(d.db.QueryRow(ctx, `select exists(select from pg_stat_activity
 where datname=current_database() and query like $1
 and cardinality(pg_blocking_pids(pid))>0)`, pattern).Scan(&blocked))
		if blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
}
