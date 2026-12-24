package store

import (
	"strings"
	"testing"
	"time"
)

func TestAlertDeliveryMigration(t *testing.T) {
	p := emptyTrendTestStore(t)
	migrationExec(t, p, "create table schema_migrations(version text primary key,applied_at timestamptz not null default now())")
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		v, up := strings.CutSuffix(entry.Name(), ".up.sql")
		if !up || v >= "00040" {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		migrationExec(t, p, string(sql))
		migrationExec(t, p, "insert into schema_migrations(version) values($1)", v)
	}
	migrationExec(t, p, `insert into events(objectid,clock,value) values (1,1,1);
 insert into actions(name) values ('original');
 insert into alerts(eventid,actionid,status,retries,next_attempt_at,idempotency_key)
 select e.eventid,a.actionid,i,3,2000000000,case when i=0 then '' else 'key'||i end
 from events e cross join actions a cross join generate_series(0,3)i;
 insert into alert_deliveries(alertid,attempt,status) select alertid,3,status from alerts where status in (1,2);
 insert into escalation_recipient_progress select alertid,1,'a'::bytea,0 from alerts where status=0;
 create table original_alerts as select * from alerts;
 create table original_history as select * from alert_deliveries`)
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
	migrationCheck(t, p, "select count(*)=1 from schema_migrations where version='00040_alert_delivery_lease'")
	migrationCheck(t, p, "select count(*)=4 and bool_and(delivery_generation=0 and delivery_lease_until is null and active_step_id is null and to_jsonb(a)-'active_step_id'-'delivery_generation'-'delivery_lease_until'=to_jsonb(o)) from alerts a join original_alerts o using(alertid)")
	migrationCheck(t, p, "select count(*)=2 and bool_and(delivery_generation is null and to_jsonb(d)-'delivery_generation'=to_jsonb(o)) from alert_deliveries d join original_history o using(deliveryid)")
	migrationCheck(t, p, "select count(*)=1 from escalation_recipient_progress where step=1 and previous_delivery=0")
	migrationExec(t, p, "delete from actions")
	migrationCheck(t, p, "select not exists(select from alerts) and not exists(select from alert_deliveries) and not exists(select from escalation_recipient_progress)")
}
