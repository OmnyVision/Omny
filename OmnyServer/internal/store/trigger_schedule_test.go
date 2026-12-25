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

func TestIS47DiscoveryUpgrade(t *testing.T) {
	p := beforeAlertMigration(t, "00050")
	migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_) values(1,'k','k');
 insert into lld_rule(hostid,name,key_)values(1,'discovery','list');
 insert into discovered_objects(lld_ruleid,discovery_key,macro_values)values(1,'stable','{"{#KEY}":"k"}');
 insert into trigger_prototypes(lld_ruleid,name,expression)values(1,'lost','{h:{#KEY}.nodata(5m)}=1');
 insert into triggers(description,expression) select 'lost','{h:k.nodata(5m)}=1' from generate_series(1,3);
 insert into events(source,object,objectid,clock,value,name)values(0,0,1,100,1,'lost');
 insert into problem(eventid,objectid,clock,name)values(1,1,100,'lost');
 update trigger_schedule set due_clock=null where triggerid=1`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=3 and min(candidates)=3 from lld_trigger_candidates")
	migrationCheck(t, p, "select count(*)=3 and count(discovery_objectid)=0 from triggers")
	// Operator confirms the first ID, disables a duplicate and leaves the
	// independently created third rule untouched.
	migrationExec(t, p, `update triggers set discovery_objectid=1,discovery_prototypeid=1 where triggerid=1;
 update triggers set status=1 where triggerid=2`)
	migrationCheck(t, p, `select count(*)=1 and (select count(*) from events)=1
 and (select due_clock is null from trigger_schedule where triggerid=1)
 and (select count(*)=2 from trigger_schedule)
 and (select discovery_objectid is null and status=0 from triggers where triggerid=3)
 from problem where eventid=1 and r_eventid is null`)
}

func TestIS47RemovedOwnerUpgrade(t *testing.T) {
	p := beforeAlertMigration(t, "00052")
	migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_) values(1,'k','k');
 insert into lld_rule(hostid,name,key_) values(1,'discovery','list');
 insert into discovered_objects(lld_ruleid,discovery_key,state) values(1,'old','removed');
 insert into trigger_prototypes(lld_ruleid,name,expression)values(1,'lost','{h:k.nodata(5m)}=1');
 insert into triggers(description,expression,discovery_objectid,discovery_prototypeid) values('lost','{h:k.nodata(5m)}=1',1,1);
 insert into functions(triggerid,itemid,name) values(1,1,'nodata');
 insert into events(source,object,objectid,clock,value,name)values(0,0,1,100,1,'lost');
 insert into problem(eventid,objectid,clock,name)values(1,1,100,'lost');
 insert into problem_hosts(eventid,hostid,host_name)values(1,1,'h')`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, `select discovery_suspended and status=0 and not exists(select from functions)
 and not exists(select from trigger_schedule) and exists(select from items where itemid=1)
 and exists(select from problem join problem_hosts using(eventid) where eventid=1 and r_eventid is null and host_name='h')
 from triggers where triggerid=1`)
}
