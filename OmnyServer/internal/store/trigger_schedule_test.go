package store

import (
	"testing"
	"time"
)

func TestIS47Migration(t *testing.T) {
	p := beforeAlertMigration(t, "00049")
	migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_) values(1,'k','k');
 insert into history(itemid,clock,ns,value)values(1,100,123,1);
 insert into triggers(description,expression) select 'old','{h:k.nodata(5m)}>0' from generate_series(1,130);
 update triggers set status=1 where triggerid=2`)
	migrateAlertsConcurrently(t, p)
	ctx := t.Context()
	if err := p.SeedTriggers(ctx); err != nil {
		t.Fatal(err)
	}
	migrationCheck(t, p, "select count(*)=127 from trigger_schedule")
	clock := func() time.Time { return time.Unix(399, 0) }
	if _, err := p.CheckTrigger(ctx, 1, clock); err != nil {
		t.Fatal(err)
	}
	migrateAlertsConcurrently(t, p)
	for range 2 {
		if err := p.SeedTriggers(ctx); err != nil {
			t.Fatal(err)
		}
	}
	migrationCheck(t, p, "select count(*)=129 and (select due_clock=400 and due_ns=123 from trigger_schedule where triggerid=1) from trigger_schedule")
	for range 2 {
		if _, err := p.CheckTrigger(ctx, 1, func() time.Time { return time.Unix(401, 0) }); err != nil {
			t.Fatal(err)
		}
	}
	migrationCheck(t, p, "select count(*)=1 and (select count(*)=1 from alert_event_jobs) from events")
}
