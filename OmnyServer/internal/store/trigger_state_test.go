package store

import (
	"testing"

	"omny.dev/server/internal/model"
)

func TestAlertTriggerStateMigration(t *testing.T) {
	p := beforeAlertMigration(t, "00045")
	migrationExec(t, p, `insert into triggers(description,expression) values ('closed','1>0'),('active','1>0');
 insert into events(objectid,clock,value) values(2,100,1);
 insert into problem(eventid,objectid,clock) values(1,2,100)`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select count(*)=1 from schema_migrations where version='00045_trigger_opening_version'")
	ctx := t.Context()
	state := func(id uint64) TriggerState {
		s, err := p.GetTriggerState(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	initial := state(1)
	if initial.OpeningID != 0 || state(2).OpeningID != 1 {
		t.Fatal("migration changed existing state")
	}
	pr := model.Problem{ObjectID: 1, Clock: 100}
	opened, err := p.CreateProblem(ctx, pr, initial.Version)
	if err != nil || opened.EventID == 0 {
		t.Fatal(opened, err)
	}
	if id, err := p.RecoverProblem(ctx, 1, opened.EventID, 100); err != nil || id == 0 {
		t.Fatal(id, err)
	}
	migrationExec(t, p, "update alert_event_jobs set finished_at=now()-interval '31 days',outcome='no_actions'")
	if err := p.CleanupClosedProblems(ctx, 101); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanupEvents(ctx, 101); err != nil {
		t.Fatal(err)
	}
	migrationCheck(t, p, "select not exists(select from events where objectid=1) and not exists(select from problem where objectid=1)")
	after := state(1)
	if after.OpeningID != 0 || after.Version == initial.Version {
		t.Fatal(initial, after)
	}
	if stale, err := p.CreateProblem(ctx, pr, initial.Version); err != nil || stale.EventID != 0 {
		t.Fatal(stale, err)
	}
	migrationCheck(t, p, "select not exists(select from alert_event_jobs) and not exists(select from events where objectid=1)")
	if fresh, err := p.CreateProblem(ctx, pr, after.Version); err != nil || fresh.EventID == 0 {
		t.Fatal(fresh, err)
	}
}
