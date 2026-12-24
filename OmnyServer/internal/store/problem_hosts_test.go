package store

import (
	"context"
	"testing"

	"omny.dev/server/internal/model"
)

func TestAlertHostMigration(t *testing.T) {
	p := beforeAlertMigration(t, "00046")
	migrationExec(t, p, `insert into hosts(name) values('db-01');
 insert into items(hostid,name,key_) values(1,'first','k');
 insert into triggers(description,expression) values ('a','1'),('b','1');
 insert into functions(triggerid,itemid,name) values(1,1,'last'),(2,1,'last');
 insert into actions(name) values('a');
 insert into events(objectid,clock,value) values (1,1,1),(2,1,1);
 insert into problem(eventid,objectid,clock) values(1,1,1),(2,2,1);
 insert into alert_event_jobs(eventid,planned) values (1,true),(2,false);
 insert into alert_event_operations(eventid,dedupe_key,position,actionid,subject,message,idempotency_key)
 values(1,'1:1:1',0,1,'original','text','stable');
 create table prior_jobs as select * from alert_event_jobs`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=1 from schema_migrations where version='00046_problem_hosts'")
	migrationCheck(t, p, "select not exists(select from problem_hosts) and not exists(select * from prior_jobs except select * from alert_event_jobs)")
	ctx := t.Context()
	j, err := p.ClaimAlertJob(ctx)
	if err != nil || j.EventID != 1 {
		t.Fatal(j, err)
	}
	keys, err := p.PlanAlertJob(ctx, j, func(context.Context, AlertQueries, model.Problem) (AlertPlan, error) {
		t.Fatal("replanned")
		return AlertPlan{}, nil
	})
	if err != nil || len(keys) != 1 {
		t.Fatal(keys, err)
	}
	if done, err := p.EnqueueAlert(ctx, j, keys[0]); err != nil || !done {
		t.Fatal(done, err)
	}
	migrationCheck(t, p, "select subject='original' and idempotency_key='stable' from alerts")
	j, err = p.ClaimAlertJob(ctx)
	if err != nil || j.EventID != 2 {
		t.Fatal(j, err)
	}
	_, err = p.PlanAlertJob(ctx, j, func(ctx context.Context, q AlertQueries, pr model.Problem) (AlertPlan, error) {
		id, name, err := q.ProblemHost(ctx, pr.EventID, pr.ObjectID)
		if err == nil && (id != 1 || name != "db-01") {
			t.Error(id, name)
		}
		return AlertPlan{Outcome: "no_actions"}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	migrationCheck(t, p, "select count(*)=1 and min(eventid)=2 from problem_hosts")
	migrationExec(t, p, "delete from problem where eventid=2")
	migrationCheck(t, p, "select not exists(select from problem_hosts)")
}

func TestAlertHostLegacyQueue(t *testing.T) {
	p := beforeAlertMigration(t, "00038")
	migrationExec(t, p, `insert into events(objectid,clock,value) values (1,1,1);
 insert into problem(eventid,objectid,clock) values(1,1,1);
 insert into actions(name) values ('original');
 insert into alerts(eventid,actionid,status,retries,next_attempt_at,idempotency_key)
 values(1,1,0,3,2000000000,'legacy');
 create table prior_queue as select * from alerts`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=1 and bool_and(to_jsonb(a) @> to_jsonb(o)) from alerts a join prior_queue o using(alertid)")
	migrationCheck(t, p, "select not exists(select from alert_event_jobs) and not exists(select from problem_hosts) and exists(select from problem where eventid=1)")
}
