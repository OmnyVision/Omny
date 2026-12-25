package history

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/lld"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

func (d *diskDiscovery) diskID() uint64 {
	d.Helper()
	var id uint64
	d.check(d.db.QueryRow(d.ctx, "select itemid from items where hostid=1 and key_='disk[sda]'").Scan(&id))
	return id
}

func (d *diskDiscovery) copyOf(master uint64, key string) uint64 {
	d.Helper()
	child, err := d.pg.CreateItem(d.ctx, model.Item{HostID: 1, Name: key, Key: key, Type: model.ItemTypeDependent, MasterItemID: &master})
	d.check(err)
	return child.ItemID
}

func (d *diskDiscovery) measure(id uint64, tag, value string) {
	d.Helper()
	d.write(LocalSample("test", tag, model.HistoryValue{ItemID: id, Clock: d.now.Unix(), Value: value}))
}

func TestIS47RecreateRule(t *testing.T) {
	d := newDiskDiscovery(t)
	old := d.sendPulse("A")
	child := d.copyOf(old, "slot.copy")
	d.check(d.pg.DeleteLLDRule(d.ctx, d.rule.LLDRuleID))
	d.rule = d.createDiskRule()
	d.exec(`create function reject_recreate() returns trigger language plpgsql as $$
 begin raise exception 'insert failed'; end $$;
 create trigger reject_recreate before insert on items for each row execute function reject_recreate()`)
	_, err := lld.NewEngine(d.pg).Run(d.ctx, d.rule)
	if err == nil || errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected database error: %v", err)
	}
	d.expect("select itemid=$1 from items where hostid=1 and key_='disk[sda]'", old)
	d.expect("select master_itemid=$1 from items where itemid=$2", old, child)
	d.exec("drop trigger reject_recreate on items")
	var first uint64
	for i := range 2 {
		_, err = lld.NewEngine(d.pg).Run(d.ctx, d.rule)
		d.check(err)
		id := d.diskID()
		if id == old || (i == 1 && id != first) {
			t.Fatalf("item IDs old=%d first=%d current=%d", old, first, id)
		}
		first = id
	}
	d.expect("select count(*)=1 from triggers t join discovered_objects o on o.id=t.discovery_objectid where o.lld_ruleid=$1", d.rule.LLDRuleID)
	d.expect("select count(*)=1 from history where itemid=$1", old)
	d.expect("select master_itemid=$1 from items where itemid=$2", first, child)
	d.due(d.worker, 1)
	d.due(d.replica(), 0)
	d.expect("select count(*)=1 from problem where r_eventid is null")
}

func TestIS47DependentHandoff(t *testing.T) {
	d := newDiskDiscovery(t)
	old := d.diskID()
	child := d.copyOf(old, "slot.copy")
	leaf := d.copyOf(child, "slot.leaf")
	tr, err := d.pg.CreateTrigger(d.ctx, model.Trigger{Description: "lost slot copy", Expression: "{demo:slot.copy.nodata(5s)}=1"})
	d.check(err)
	sample := func(id uint64, tag, value string) {
		d.measure(id, tag, value)
		d.drain()
		d.check(d.worker.ProcessItem(d.ctx, child))
	}
	sample(old, "A", "10")
	d.now = d.now.Add(2 * time.Second)
	d.discover("B", lld.NewEngine(d.pg))
	next := d.diskID()
	if old == next {
		t.Fatal("shared source history")
	}
	sample(next, "B", "42")
	d.expect("select master_itemid=$1 and dependent_version=1 from items where itemid=$2", next, child)
	d.expect("select master_itemid=$1 and dependent_version=0 from items where itemid=$2", child, leaf)
	for _, id := range []uint64{child, leaf} {
		d.expect("select array_agg(value order by clock)=array[10,42]::float8[] from history where itemid=$1", id)
	}
	d.now = d.now.Add(3 * time.Second)
	_, err = d.worker.ProcessDue(d.ctx)
	d.check(err)
	d.expect("select not exists(select from problem where objectid=$1)", tr.TriggerID)
	d.now = d.now.Add(2 * time.Second)
	_, err = d.replica().ProcessDue(d.ctx)
	d.check(err)
	d.due(d.worker, 0)
	d.expect("select count(*)=1 from problem where objectid=$1 and r_eventid is null", tr.TriggerID)
}

func TestIS47DependentHandoffQueue(t *testing.T) {
	d := newDiskDiscovery(t)
	old := d.diskID()
	child := d.copyOf(old, "slot.delta")
	fixed := d.copyOf(old, "object.copy")
	d.exec(`update items set params=(select params from items where itemid=$1) where itemid=$2`, old, fixed)
	d.exec(`update items set preprocessing='[{"type":5}]' where itemid=$1`, child)
	d.measure(old, "a1", "100")
	d.drain()
	d.now = d.now.Add(time.Second)
	d.measure(old, "a2", "150")
	d.expect("select count(*)=2 from dependent_work where outcome is null")
	d.exec(`create function reject_delete() returns trigger language plpgsql as $$
 begin raise exception 'delete failed'; end $$;
 create trigger reject_delete before delete on items for each row execute function reject_delete()`)
	d.now = d.now.Add(time.Second)
	d.exec(`insert into history_text(itemid,clock,ns,value)values(1,$1,0,'[{"{#DEV}":"sda","{#SERIAL}":"B"}]')`, d.now.Unix())
	if _, err := lld.NewEngine(d.pg).Run(d.ctx, d.rule); err == nil {
		t.Fatal("expected rollback")
	}
	d.expect("select master_itemid=$1 and dependent_version=1 from items where itemid=$2", old, child)
	d.expect("select last_value='100' from preprocessing_state where item_id=$1", child)
	d.expect("select status=0 and master_itemid=$1 from items where itemid=$2", old, fixed)
	d.exec("drop trigger reject_delete on items")
	_, err := lld.NewEngine(d.pg).Run(d.ctx, d.rule)
	d.check(err)
	d.expect("select not exists(select from preprocessing_state where item_id=$1)", child)
	d.expect("select status=1 and master_itemid is null and (params->>'_lld_detached_master_id')::bigint=$1 from items where itemid=$2", old, fixed)
	d.measure(d.diskID(), "b1", "7")
	d.drain()
	d.expect("select count(*)=2 from dependent_work where outcome='changed'")
	d.expect("select array_agg(value order by clock)=array[100,7]::float8[] from history where itemid=$1", child)
	d.expect("select count(*)=1 from history where itemid=$1", fixed)
}

// Hold the destination while the worker claims A. A handoff must wait on
// the source until this edge commits, then B can feed the same destination.
func TestIS47DependentHandoffRace(t *testing.T) {
	d := newDiskDiscovery(t)
	old := d.diskID()
	child := d.copyOf(old, "slot.copy")
	d.measure(old, "a1", "10")
	d.now = d.now.Add(2 * time.Second)
	d.exec(`insert into history_text(itemid,clock,ns,value)values(1,$1,0,'[{"{#DEV}":"sda","{#SERIAL}":"B"}]')`, d.now.Unix())
	lock, err := pgx.Connect(d.ctx, d.dsn)
	d.check(err)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer func() {
		if err := lock.Close(d.ctx); err != nil {
			t.Error(err)
		}
	}()
	tx, err := lock.Begin(d.ctx)
	d.check(err)
	defer func() {
		if err := tx.Rollback(d.ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Error(err)
		}
	}()
	_, err = tx.Exec(d.ctx, "select from items where itemid=$1 for update", child)
	d.check(err)
	ctx, cancel := context.WithTimeout(d.ctx, 4*time.Second)
	defer cancel()
	worker := d.connect()
	processed := make(chan error, 1)
	wg.Go(func() { _, err := worker.ProcessDependent(ctx); processed <- err })
	d.waitForLock(ctx, "WITH source AS MATERIALIZED%")
	moved := make(chan error, 1)
	wg.Go(func() { _, err := lld.NewEngine(d.pg).Run(ctx, d.rule); moved <- err })
	d.waitForLock(ctx, "SELECT i.itemid,%")
	d.check(tx.Commit(ctx))
	d.check(<-processed)
	d.check(<-moved)
	d.expect("select outcome='stored' and attempt=1 from dependent_work where target_id=$1", child)
	d.measure(d.diskID(), "b1", "42")
	d.drain()
	d.expect("select array_agg(value order by clock)=array[10,42]::float8[] from history where itemid=$1", child)
}
