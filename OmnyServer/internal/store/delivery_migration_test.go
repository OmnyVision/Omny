package store

import (
	"strings"
	"testing"
	"time"
)

func beforeAlertMigration(t *testing.T, version string) *Postgres {
	p := emptyTrendTestStore(t)
	migrationExec(t, p, "create table schema_migrations(version text primary key,applied_at timestamptz not null default now())")
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		v, up := strings.CutSuffix(entry.Name(), ".up.sql")
		if !up || v >= version {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		migrationExec(t, p, string(sql))
		migrationExec(t, p, "insert into schema_migrations(version) values($1)", v)
	}
	return p
}

func migrateAlertsConcurrently(t *testing.T, p *Postgres) {
	done := make(chan error, 2)
	start := time.Now()
	for range 2 {
		go func() { done <- p.migrate(t.Context()) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	t.Log("parallel migration", time.Since(start))
	if err := p.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestAlertDeliveryMigration(t *testing.T) {
	p := beforeAlertMigration(t, "00040")
	migrationExec(t, p, `insert into events(objectid,clock,value) values (1,1,1);
 insert into actions(name) values ('original');
 insert into alerts(eventid,actionid,status,retries,next_attempt_at,idempotency_key)
 select e.eventid,a.actionid,i,3,2000000000,case when i=0 then '' else 'key'||i end
 from events e cross join actions a cross join generate_series(0,3)i;
 insert into alert_deliveries(alertid,attempt,status) select alertid,3,status from alerts where status in (1,2);
 insert into escalation_recipient_progress select alertid,1,'a'::bytea,0 from alerts where status=0;
 create table original_alerts as select * from alerts;
 create table original_history as select * from alert_deliveries`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=1 from schema_migrations where version='00040_alert_delivery_lease'")
	migrationCheck(t, p, "select count(*)=4 and bool_and(delivery_generation=0 and delivery_lease_until is null and active_step_id is null and not a.recipient_required and to_jsonb(a)-'recipient_required'-'active_step_id'-'delivery_generation'-'delivery_lease_until'=to_jsonb(o)) from alerts a join original_alerts o using(alertid)")
	migrationCheck(t, p, "select count(*)=2 and bool_and(delivery_generation is null and to_jsonb(d)-'delivery_generation'=to_jsonb(o)) from alert_deliveries d join original_history o using(deliveryid)")
	migrationCheck(t, p, "select count(*)=1 from escalation_recipient_progress where step=1 and previous_delivery=0")
	migrationExec(t, p, "delete from actions")
	migrationCheck(t, p, "select not exists(select from alerts) and not exists(select from alert_deliveries) and not exists(select from escalation_recipient_progress)")
}

func TestAlertRecoveryMigration(t *testing.T) {
	p := beforeAlertMigration(t, "00042")
	migrationExec(t, p, `insert into events(objectid,clock,value) values(1,1,1),(1,1,0),(2,2,1);
 insert into problem(eventid,objectid,clock,r_eventid,r_clock) values(1,1,1,2,1),(3,2,2,null,null);
 insert into actions(name) values('action');
 insert into escalations(name) values('steps');
 insert into escalation_steps(escalationid,step) values(1,1);
 insert into alert_event_jobs(eventid,planned,attempt,lease_until) values(3,true,2,now()+interval '1 minute');
 insert into alert_event_operations(eventid,dedupe_key,position,actionid,subject,message,idempotency_key) values(3,'3:1:1',0,1,'s','m','key');
 insert into alerts(eventid,actionid,status,retries,next_attempt_at,dedupe_key,idempotency_key,delivery_generation)
 select 3,1,i,4,9000,'key'||i,'external'||i,6 from generate_series(0,3)i;
 update alerts set delivery_lease_until=now()+interval '1 minute',active_step_id=1,escalation_id=1 where status=0;
 insert into alert_deliveries(alertid,attempt,status,delivery_generation) values(2,1,1,5);
 insert into escalation_recipient_progress values(1,1,'recipient',0);
 `)
	tables := []string{"alerts", "alert_event_jobs", "alert_event_operations", "alert_deliveries", "escalation_recipient_progress", "problem", "events"}
	for _, name := range tables {
		migrationExec(t, p, "create table original_"+name+" as select * from "+name)
	}
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=1 from schema_migrations where version='00042_alert_recovery_jobs'")
	migrationCheck(t, p, "select count(*)=1 and bool_and(recovery_of is null) from alert_event_jobs")
	for _, name := range tables {
		migrationCheck(t, p, "select (select jsonb_agg(to_jsonb(x)-'recipient_required'-'recovery_of' order by to_jsonb(x)) from "+name+" x)=(select jsonb_agg(to_jsonb(x) order by to_jsonb(x)) from original_"+name+" x)")
	}
}

func TestAlertRecoveryRecipientMigration(t *testing.T) {
	p := beforeAlertMigration(t, "00043")
	migrationExec(t, p, `insert into events(objectid,clock,value) values (1,1,0);
 insert into actions(name) values ('a');
 insert into users(username,passwd) values ('receiver','disabled');
 insert into alerts(eventid,actionid,userid,dedupe_key)
 select 1,1,userid,'recovery:v2:1:1:1' from users where username='receiver';
 insert into alerts(eventid,actionid,dedupe_key) values(1,1,'recovery:v2:1:1:2')`)
	migrateAlertsConcurrently(t, p)
	migrationExec(t, p, "delete from users where username='receiver'")
	migrationCheck(t, p, "select count(*)=2 and bool_and(userid is null and recipient_required=(dedupe_key='recovery:v2:1:1:1')) from alerts")
}

func TestAlertRecoveryRoutingMigration(t *testing.T) {
	p := beforeAlertMigration(t, "00044")
	migrationExec(t, p, `insert into actions(name) values ('a');
 insert into users(username,passwd) values ('receiver','disabled');
 insert into action_operations(actionid,op_type,userid) select 1,'recovery',userid from users where username='receiver';
 insert into action_operations(actionid,op_type) values(1,'recovery'),(1,'notify');
 insert into alert_event_jobs(eventid,planned,recovery_of) values(2,true,1);
 insert into alert_event_operations(eventid,dedupe_key,position,actionid,subject,message,idempotency_key)
 values(2,'recovery:v2:2:1:2',0,1,'s','m','stable')`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=1 from schema_migrations where version='00044_recovery_routing'")
	migrationCheck(t, p, "select count(*)=1 and bool_and(recipient_required and idempotency_key='stable') from alert_event_operations")
	migrationExec(t, p, "delete from users where username='receiver'")
	migrationCheck(t, p, "select count(*)=3 and bool_and(userid is null and recipient_required=(op_type='recovery')) from action_operations")
	migrationExec(t, p, "update action_operations set recipient_required=false where operationid=2")
	migrationCheck(t, p, "select not recipient_required from action_operations where operationid=2")
}
