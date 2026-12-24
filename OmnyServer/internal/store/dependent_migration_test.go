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

func TestDependentDeltaUpgrade(t *testing.T) {
	p := beforeAlertMigration(t, "00047")
	migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_,type,master_itemid,preprocessing) values
 (1,'a','a',2,null,'[]'),(1,'b','b',18,1,'[{"type":5}]'),
 (1,'c','c',18,2,'[{"type":5}]'),(1,'d','d',2,null,'[]'),
 (1,'rate','rate',18,1,'[{"type":6}]'),(1,'filter','filter',18,1,'[{"type":9,"params":"30"}]'),
 (1,'stale','stale',18,4,'[{"type":5}]');
 insert into history(itemid,clock,ns,value) values(1,100,0,100),(2,100,0,100),(4,100,0,10);
 insert into preprocessing_state(item_id,state_key,last_value,last_timestamp,version) values
 (2,'delta','100',100,1),(3,'delta','100',100,1),(5,'delta_per_second','100',159,1),
 (6,'throttling','100',159,1),(7,'delta','100',100,1)`)
	migrateAlertsConcurrently(t, p)
	write := func(id uint64, clock int64, value string) {
		t.Helper()
		if err := p.InsertHistory(t.Context(), []model.HistoryValue{{ItemID: id, Clock: clock, Value: value}}); err != nil {
			t.Fatal(err)
		}
		for {
			ok, err := p.ProcessDependent(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
		}
		migrationCheck(t, p, "select not exists(select from dependent_work where outcome is null)")
	}
	write(1, 160, "105")
	migrationCheck(t, p, "select value=5 from history where itemid=2 and clock=160")
	migrationCheck(t, p, "select value=5 from history where itemid=3 and clock=160")
	migrationCheck(t, p, "select value=0 from history where itemid=5 and clock=160")
	migrationCheck(t, p, "select value=105 from history where itemid=6 and clock=160")
	if err := p.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	write(1, 170, "115")
	migrationCheck(t, p, "select value=10 from history where itemid=2 and clock=170")
	migrationCheck(t, p, "select value=1 from history where itemid=5 and clock=170")
	migrationExec(t, p, "update items set master_itemid=4 where itemid=2")
	write(4, 180, "12")
	migrationCheck(t, p, "select count(*)=2 and bool_and(value=12) from history where itemid in(2,7) and clock=180")
}

func TestDependentExistingState(t *testing.T) {
	p := beforeAlertMigration(t, "00048")
	migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_,type,master_itemid,preprocessing) values
 (1,'a','a',2,null,'[]'),(1,'b','b',18,1,'[{"type":5}]'),
 (1,'fresh','fresh',18,1,'[{"type":5}]'),(1,'moved','moved',18,1,'[{"type":5}]'),
 (1,'ambiguous','ambiguous',18,1,'[{"type":5}]');
 update items set value_type=3 where itemid=1;
 update items set status=1 where itemid=4;
 update items set status=0 where itemid=4;
 insert into history_uint(itemid,clock,ns,value) values (1,100,0,42),(1,101,1,43),(1,101,1,42);
 insert into preprocessing_state(item_id,state_key,last_value,last_timestamp,version) values
 (2,'delta','42',100,3),(2,'dependent:delta','55',110,4),(3,'delta','42',100,3),
 (4,'delta','42',100,3),(5,'delta','42',101,3)`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, `select count(*)=2
 and count(*) filter(where item_id=2 and last_value='55' and last_timestamp=110 and version=4)=1
 and count(*) filter(where item_id=3 and last_value='42' and last_timestamp is null and version=3)=1
 from preprocessing_state where state_key='dependent:delta'`)
}

func TestDependentUintUpgrade(t *testing.T) {
	p := beforeAlertMigration(t, "00047")
	migrationExec(t, p, `insert into hosts(name) values('h');
 insert into items(hostid,name,key_,type,master_itemid,value_type,preprocessing) values
 (1,'a','a',2,null,3,'[]'),(1,'b','b',18,1,3,'[{"type":5}]'),(1,'c','c',18,2,3,'[]');
 insert into history_uint(itemid,clock,ns,value) values(1,100,0,9007199254740992),(2,100,0,9007199254740992);
 insert into preprocessing_state(item_id,state_key,last_value,last_timestamp,version) values (2,'delta','9007199254740992',100,1)`)
	migrateAlertsConcurrently(t, p)
	migrationCheck(t, p, "select last_value='9007199254740992' from preprocessing_state where state_key='dependent:delta'")
	sample := Sample{ID: "counter", Address: Address{HostID: 1, ItemID: 1}, Value: model.HistoryValue{ItemID: 1, Clock: 160, NS: 7, ValueType: model.ValueTypeUint, Value: "9007199254740993"}}
	for _, repeat := range []bool{false, true} {
		if repeat {
			p.pool.Reset()
		}
		out, err := p.CommitSamples(t.Context(), []Sample{sample})
		if err != nil || len(out) != 1 || out[0].Status != "stored" || out[0].Duplicate != repeat {
			t.Fatal(out, err)
		}
		for {
			ok, err := p.ProcessDependent(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
		}
		migrationCheck(t, p, "select count(*)=2 and count(distinct itemid)=2 and bool_and(value=1 and ns=7) from history_uint where itemid in (2,3) and clock=160")
		migrationCheck(t, p, "select count(*)=2 and bool_and(outcome='stored') from dependent_work")
	}
}
