package history

import (
	"context"
	"errors"
	"testing"
	"time"

	"omny.dev/server/internal/lld"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

func TestIS47DiscoveryHandoff(t *testing.T) {
	for _, scenario := range []string{"direct", "deadline", "after_removal"} {
		t.Run(scenario, func(t *testing.T) {
			d := newDiskDiscovery(t)
			d.due(d.worker, 1)
			var opening, original uint64
			d.check(d.db.QueryRow(d.ctx, "select eventid,itemid from problem p join functions f on f.triggerid=p.objectid").Scan(&opening, &original))
			if scenario == "after_removal" {
				d.expire()
			} else {
				d.now = d.now.Add(2 * time.Second)
			}
			d.discover("B", lld.NewEngine(d.pg))
			b := d.sendPulse("B-first")
			if original == b {
				t.Fatal("B inherited A's history")
			}
			d.expect("select count(*)=1 from discovered_objects where state='active'")
			if scenario != "after_removal" {
				d.expect("select count(*)=1 from discovered_objects where state='stale'")
			}
			peer := d.replica()
			d.check(peer.ProcessItem(d.ctx, b))
			d.expect("select count(*)=1 from problem where objectid=1 and eventid=$1 and r_eventid is null", opening)
			d.expect("select not exists(select from alert_event_jobs where recovery_of=$1)", opening)
			d.expect("select not exists(select from functions where triggerid=1)")
			if scenario == "deadline" {
				d.now = d.now.Add(5 * time.Second)
				d.due(peer, 1)
				d.due(d.worker, 0)
				d.expect("select count(*)=1 from problem where objectid=2 and r_eventid is null")
				d.expect("select count(*)=2 from alert_event_jobs")
			}
			d.now = d.now.Add(time.Second)
			d.discover("A", lld.NewEngine(d.connect()))
			d.due(peer, 1)
			d.due(d.worker, 0)
			d.check(peer.ProcessItem(d.ctx, b))
			d.expect("select count(*)=1 from events where objectid=1")
			d.expect("select count(*)=1 from problem where objectid=1 and eventid=$1 and r_eventid is null", opening)
			d.expect("select count(*)=1 from history where itemid=$1", b)
			d.expect("select not exists(select from alert_event_jobs where recovery_of=$1)", opening)
			a := d.sendPulse("A-return")
			if a == b || a == original {
				t.Fatal("A did not start a new history")
			}
			d.check(peer.ProcessItem(d.ctx, a))
			d.expect("select count(*)=1 from problem p join alert_event_jobs j on j.eventid=p.r_eventid and j.recovery_of=p.eventid where p.eventid=$1 and p.objectid=1", opening)
			d.expect("select count(*)=1 from alert_event_jobs where recovery_of=$1", opening)
			d.now = d.now.Add(5 * time.Second)
			d.due(d.worker, 1)
			d.due(peer, 0)
			d.expect("select count(*)=3 from events where objectid=1")
			d.expect("select count(*)=1 from problem where objectid=1 and eventid<>$1 and r_eventid is null", opening)
		})
	}
}

func TestIS47DiscoveryStaleOwner(t *testing.T) {
	d := newDiskDiscovery(t)
	d.due(d.worker, 1)
	d.now = d.now.Add(2 * time.Second)
	d.discover("", lld.NewEngine(d.pg))
	item := d.sendPulse("still-A")
	d.expect("select count(*)=1 from problem where objectid=1 and r_eventid is not null")
	d.now = d.now.Add(5 * time.Second)
	d.due(d.replica(), 1)
	d.now = d.now.Add(time.Second)
	d.discover("A", lld.NewEngine(d.pg))
	d.expect("select count(*)=1 from functions where triggerid=1 and itemid=$1", item)
	manual, err := d.pg.CreateTrigger(d.ctx, model.Trigger{Description: "manual", Expression: "{demo:disk[sda].nodata(5s)}=1"})
	d.check(err)
	d.due(d.worker, 1)
	var link uint64
	d.check(d.db.QueryRow(d.ctx, "select functionid from functions where triggerid=$1", manual.TriggerID).Scan(&link))
	d.now = d.now.Add(time.Second)
	d.discover("B", lld.NewEngine(d.pg))
	b := d.sendPulse("now-B")
	d.expect("select count(*)=1 from functions where functionid=$1 and triggerid=$2 and itemid=$3", link, manual.TriggerID, b)
	d.expect("select count(*)=1 from problem where objectid=$1 and r_eventid is not null", manual.TriggerID)
	d.expect("select count(*)=1 from problem where objectid=1 and r_eventid is null")
}

// A delayed run can still see the previous object as active before the new
// discovery run reaches its grace-period step.
func TestIS47DiscoveryLateBinding(t *testing.T) {
	d := newDiskDiscovery(t)
	d.due(d.worker, 1)
	protos, err := d.pg.ListTriggerPrototypes(d.ctx, d.rule.LLDRuleID)
	d.check(err)
	peer := d.connect()
	d.now = d.now.Add(time.Second)
	d.discover("B", lld.NewEngine(beforeDiskBinding{d.pg, func() {
		err := peer.UpsertDiscoveredTrigger(d.ctx, 1, protos[0], model.Trigger{Description: "lost A", Expression: "{demo:disk[sda].nodata(5s)}=1"})
		if !errors.Is(err, store.ErrTriggerConfig) {
			t.Fatalf("foreign binding: %v", err)
		}
	}}))
	d.sendPulse("B")
	d.expect("select discovery_suspended from triggers where triggerid=1")
	d.expect("select count(*)=1 from events where objectid=1")
}

func TestIS47DiscoveryHandoffRollback(t *testing.T) {
	d := newDiskDiscovery(t)
	item := d.sendPulse("A")
	d.exec(`create function reject_swap() returns trigger language plpgsql as $$
 begin raise exception 'insert failed'; end $$;
 create trigger reject_swap before insert on items for each row execute function reject_swap()`)
	d.now = d.now.Add(time.Second)
	d.exec(`insert into history_text(itemid,clock,ns,value)values(1,$1,0,'[{"{#DEV}":"sda","{#SERIAL}":"B"}]')`, d.now.Unix())
	ctx, cancel := context.WithTimeout(d.ctx, 4*time.Second)
	defer cancel()
	if _, err := lld.NewEngine(d.pg).Run(ctx, d.rule); err == nil {
		t.Fatal("expected insert failure")
	}
	d.expect("select count(*)=1 from items where itemid=$1 and hostid=1 and key_='disk[sda]'", item)
	d.expect("select count(*)=1 from functions where triggerid=1 and itemid=$1", item)
	d.expect("select not discovery_suspended from triggers where triggerid=1")
	d.expect("select due_clock=$1 from trigger_schedule where triggerid=1", d.now.Unix()+4)
	d.exec("drop trigger reject_swap on items")
	d.now = d.now.Add(time.Second)
	d.discover("B", lld.NewEngine(d.pg))
	d.expect("select count(*)=1 from history where itemid=$1", item)
}

func TestIS47DiscoveryHandoffRace(t *testing.T) {
	d := newDiskDiscovery(t)
	d.now = d.now.Add(2 * time.Second)
	d.exec(`insert into history_text(itemid,clock,ns,value)values(1,$1,0,'[{"{#DEV}":"sda","{#SERIAL}":"B"}]')`, d.now.Unix())
	d.raceClaimedDeadline("UPDATE triggers t SET discovery_suspended=%", func(ctx context.Context) error {
		e := lld.NewEngine(d.pg)
		e.SetClock(func() time.Time { return d.now })
		_, err := e.Run(ctx, d.rule)
		return err
	})
	d.expect("select count(*)=1 from problem where objectid=1 and r_eventid is null")
	b := d.sendPulse("B-after-claim")
	d.check(d.replica().ProcessItem(d.ctx, b))
	d.expect("select count(*)=1 from events where objectid=1")
	d.expect("select not exists(select from alert_event_jobs where recovery_of is not null)")
	d.expect("select not exists(select from trigger_schedule where triggerid=1)")
}
