package store

import (
	"testing"

	"omny.dev/server/internal/model"
)

func TestDependentMigration(t *testing.T) {
	for _, next := range []string{"00038", "00047"} {
		t.Run(next, func(t *testing.T) {
			p := beforeAlertMigration(t, next)
			migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_,type,master_itemid) values(1,'a','a',2,null),(1,'b','b',18,1);
 insert into history(itemid,clock,ns,value) values(1,100,123,21),(2,200,0,21);
 insert into ingest_jobs(itemid) values(1);
 insert into preprocessing_state(item_id,state_key,last_value,last_timestamp,version) values(2,'delta','21',200,3);
 insert into item_state(itemid,last_clock) values(2,200)`)
			migrateAlertsConcurrently(t, p)
			migrationCheck(t, p, `select count(*)=1 and not exists(select from dependent_work)
 and (select count(*) from history)=2 and (select count(*) from ingest_jobs)=1
 and (select version=3 and last_value='21' from preprocessing_state)
 and to_regclass('items_dependent_master') is not null from schema_migrations where version='00047_dependent_metrics'`)
			if err := p.InsertHistory(t.Context(), []model.HistoryValue{{ItemID: 1, Clock: 150, Value: "22"}}); err != nil {
				t.Fatal(err)
			}
			if ok, err := p.ProcessDependent(t.Context()); !ok || err != nil {
				t.Fatal(ok, err)
			}
			migrationCheck(t, p, `select count(*)=1 and (select last_clock=200 from item_state where itemid=2)
 and (select count(*) from ingest_jobs)=2 from history where itemid=2 and value=22 and clock=150`)
		})
	}
}

func TestDependentCycleDetection(t *testing.T) {
	if checkPath([]int64{1, 2}, 1) != "cycle" || checkPath(make([]int64, 16), 17) != "" || checkPath(make([]int64, 17), 18) != "depth" {
		t.Fatal("invalid path classification")
	}
}
