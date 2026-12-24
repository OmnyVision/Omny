package alerter

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

func TestAlertHostRouting49(t *testing.T) {
	for _, tc := range []struct {
		host, other, label, value string
		op                        int
		wantO, wantR              uint64
	}{
		{"db-01", "web-01", "eq", "db-01", alerting.OpEqual, 1, 1},
		{"db-01", "web-01", "ne", "db-01", alerting.OpNotEqual, 0, 0},
		{"db-01", "web-01", "contains", "db-", alerting.OpContains, 1, 1},
		{"db-01", "web-01", "wrong", "web-01", alerting.OpEqual, 0, 0},
		{"web-01", "db-01", "eq", "db-01", alerting.OpEqual, 0, 0},
		{"web-01", "db-01", "ne", "db-01", alerting.OpNotEqual, 1, 1},
		{"web-01", "db-01", "contains", "db-", alerting.OpContains, 0, 0},
		{"web-01", "db-01", "own", "web-01", alerting.OpEqual, 1, 1},
		{"db-01", "web-01", "suppress", "db-", -1, 0, 1},
		{"web-01", "db-01", "suppress", "db-", -1, 1, 1},
	} {
		t.Run(tc.host+"/"+tc.label, func(t *testing.T) {
			f := setup(t)
			mt := f.media()
			f.sql("update hosts set name=$1,visible_name=$2", tc.host, tc.other)
			f.sql("update triggers set description=$1, expression=$2", tc.other, "{"+tc.host+":k.last()}>0")
			f.sql("insert into action_operations(actionid,op_type,mediatypeid) values($1,'recovery',$2)", f.action, mt)
			if tc.op < 0 {
				f.sql("insert into event_suppressions(name,conditions) values('s',jsonb_build_object('host_contains',$1::text))", tc.value)
			} else {
				f.sql("insert into action_conditions(actionid,conditiontype,operator,value) values($1,$2,$3,$4)", f.action, alerting.CondHost, tc.op, tc.value)
			}
			cfg := cache.New()
			h := f.number("select hostid from hosts")
			host, err := f.GetHost(t.Context(), h)
			f.check(err)
			it, err := f.GetItem(t.Context(), f.item)
			f.check(err)
			cfg.AddHost(host)
			cfg.AddItem(it)
			clock := time.Now().Unix() - 2
			f.sql("insert into history(itemid,clock,ns,value) values($1,$2,1,1)", f.item, clock)
			e := trigger.NewEngine(f.Postgres, cfg, zerolog.Nop())
			f.check(e.ProcessItem(t.Context(), f.item))
			o := f.number("select eventid from problem")
			f.next(false)
			count := func(id uint64) uint64 {
				return f.number("select count(*) from alerts where eventid=$1 and actionid=$2 and status=0", id, f.action)
			}
			gotO := count(o)
			if tc.op < 0 && tc.wantO == 0 && gotO == 0 {
				f.expect("select outcome='suppressed' from alert_event_jobs where eventid=$1", o)
			}
			f.sql("insert into history(itemid,clock,ns,value) values($1,$2,2,0)", f.item, clock)
			f.check(e.ProcessItem(t.Context(), f.item))
			r := f.number("select r_eventid from problem where eventid=$1", o)
			f.next(false)
			gotR := count(r)
			if gotO != tc.wantO || gotR != tc.wantR {
				t.Errorf("O/R = %d/%d, want %d/%d", gotO, gotR, tc.wantO, tc.wantR)
			}
		})
	}
}

func (f *fixture) hostCondition(action uint64, op int, value string) {
	f.sql("insert into action_conditions(actionid,conditiontype,operator,value) values($1,$2,$3,$4)", action, alerting.CondHost, op, value)
}

func (f *fixture) route(name string, media uint64) uint64 {
	id := f.number("insert into actions(name) values($1) returning actionid", name)
	f.sql("insert into action_operations(actionid,op_type,mediatypeid) values($1,'notify',$2),($1,'recovery',$2)", id, media)
	return id
}

func (f *fixture) expectRoutes(event uint64, recovery bool, actions ...uint64) {
	f.Helper()
	f.expect("select count(*)=$2 from alerts where eventid=$1", event, len(actions))
	for _, action := range actions {
		f.expect(`select count(*)=1 from alerts a join action_operations op on op.actionid=a.actionid and op.mediatypeid=a.mediatypeid
 where a.eventid=$1 and a.actionid=$2 and a.status=0 and a.idempotency_key<>''
 and op.op_type=case when $3 then 'recovery' else 'notify' end
 and a.dedupe_key=(case when $3 then 'recovery:v2:' else '' end)||a.eventid||':'||a.actionid||':'||op.operationid`, event, action, recovery)
	}
}

func TestAlertHostPrimary(t *testing.T) {
	for _, first := range []string{"db-01", "web-01"} {
		t.Run(first, func(t *testing.T) {
			f := setup(t)
			mt := f.media()
			f.sql("delete from actions;delete from functions;update hosts set name='web-01',visible_name='db-01';update triggers set description='web-01',priority=3")
			web := f.number("select hostid from hosts")
			db := f.number("insert into hosts(name,visible_name) values ('db-01','web-01') returning hostid")
			if db <= web {
				t.Fatal("host order")
			}
			item := f.number("insert into items(hostid,name,key_) values($1,'db','db') returning itemid", db)
			blank := f.number("insert into items(hostid,name,key_) values(null,'template','tmpl') returning itemid")
			primary, other, id := item, f.item, db
			if first == "web-01" {
				primary, other, id = f.item, item, web
			}
			for _, i := range []uint64{blank, primary, other, primary} {
				f.check(f.AddTriggerFunction(t.Context(), f.tr, i, "last"))
			}
			media2 := f.number("insert into media_types(name,type) values('second','script') returning mediatypeid")
			eq := f.route("equal", mt)
			f.hostCondition(eq, alerting.OpEqual, "db-01")
			ne := f.route("different", media2)
			f.hostCondition(ne, alerting.OpNotEqual, "db-01")
			contains := f.route("contains", media2)
			f.hostCondition(contains, alerting.OpContains, "db-")
			f.sql("insert into action_conditions(actionid,conditiontype,operator,value) values($1,0,3,'3')", contains)
			name := f.route("description", mt)
			f.sql("insert into action_conditions(actionid,conditiontype,operator,value) values($1,1,0,'web-01')", name)
			disabled := f.route("disabled", mt)
			f.sql("update actions set status=1 where actionid=$1", disabled)
			f.sql("insert into event_correlations(name,group_by) values('group','host')")
			// The ID and name from two separate hosts must never match together.
			f.sql(`insert into event_suppressions(name,host_id,conditions) values('mixed',$1,'{"host_contains":"web-"}')`, db)
			for _, p := range []*store.Postgres{f.Postgres, f.peer()} {
				f.sql("update items set name=name;update functions set name=name")
				got, err := p.GetHostIDByTrigger(t.Context(), f.tr)
				f.check(err)
				if got != id {
					t.Fatal(got, id)
				}
			}
			e := trigger.NewEngine(f.Postgres, nil, zerolog.Nop())
			f.check(e.ProcessItem(t.Context(), other))
			o := f.number("select eventid from problem")
			f.next(false)
			f.expect("select hostid=$1 and host_name=$2 from problem_hosts where eventid=$3", id, first, o)
			f.expect("select group_key=$1 and root_eventid=$2 from correlation_state", fmt.Sprint(id), o)
			want := []uint64{eq, contains, name}
			if first == "web-01" {
				want = []uint64{ne, name}
			}
			f.expectRoutes(o, false, want...)
			r := f.recoverOpening(o)
			f.next(false)
			f.expectRoutes(r, true, want...)
		})
	}
}

func TestAlertHostSuppression(t *testing.T) {
	f := recoveryFixture(t)
	f.sql(`update hosts set name='db-01';update triggers set tags='[{"tag":"env","value":"prod"}]'`)
	for _, change := range []string{
		"", "host_id=host_id+1", "trigger_id=trigger_id+1", "tag_key='other'", "tag_value='dev'", "active_until=99",
		`conditions=conditions||'{"severity_min":5}'`,
		`conditions=conditions||'{"name_contains":"other"}'`,
		`conditions=conditions||'{"host_contains":"web-"}'`,
		`conditions=conditions||'{"host_contains":5}',active_until=99`,
		`conditions=conditions||'{"host_contains":5}',tag_value='other'`,
	} {
		f.sql("delete from event_suppressions")
		f.sql(`insert into event_suppressions(name,host_id,trigger_id,tag_key,tag_value,active_until,conditions)
 select 's',hostid,$1,'env','prod',100,'{"severity_min":3,"host_contains":"db-","name_contains":"alarm"}' from hosts`, f.tr)
		if change != "" {
			f.sql("update event_suppressions set " + change)
		}
		p, err := f.createProblem(t.Context(), model.Problem{ObjectID: f.tr, Clock: 100, Name: "alarm", Severity: 3})
		f.check(err)
		f.next(false)
		outcome := "queued"
		if change == "" {
			outcome = "suppressed"
		}
		f.expect("select outcome=$1 from alert_event_jobs where eventid=$2", outcome, p.EventID)
		f.expect("select host_name='db-01' from problem_hosts where eventid=$1", p.EventID)
		r := f.recoverOpening(p.EventID)
		f.next(false)
		f.expectRoutes(r, true, f.action)
	}
	f.sql(`update event_suppressions set tag_value='prod'`)

	p, err := f.createProblem(t.Context(), model.Problem{ObjectID: f.tr, Clock: 100, Name: "alarm", Severity: 3})
	f.check(err)
	f.next(true)
	f.expect("select last_error like 'invalid_suppression:%' from alert_event_jobs where eventid=$1", p.EventID)
	f.expect("select count(*)=0 from problem_hosts where eventid=$1", p.EventID)
}

func TestAlertHostAbsent(t *testing.T) {
	for _, mode := range []string{"missing", "template", "blank", "spaces"} {
		t.Run(mode, func(t *testing.T) {
			f := recoveryFixture(t)
			switch mode {
			case "missing":
				f.sql("delete from functions")
			case "template":
				f.sql("update items set hostid=null")
			case "blank":
				f.sql("update hosts set name=''")
			case "spaces":
				f.sql("update hosts set name='  '")
			}
			f.sql(`insert into event_correlations(name,group_by) values('host','host');insert into event_suppressions(name,conditions) values('empty','{"host_contains":""}')`)
			mt := f.number("select mediatypeid from media_types")
			for i, v := range []string{"", "db-01", ""} {
				f.hostCondition(f.route(fmt.Sprint(i), mt), i, v)
			}
			o := f.open(f.tr)
			f.next(false)
			f.expectRoutes(o, false, f.action)
			if mode == "missing" || mode == "template" {
				if _, err := f.GetHostIDByTrigger(t.Context(), f.tr); !errors.Is(err, store.ErrNotFound) {
					t.Fatal(err)
				}
				f.expect("select hostid is null from problem_hosts")
				f.expect("select count(*)=0 from correlation_state")
			} else {
				f.expect("select hostid is not null and trim(host_name)='' from problem_hosts")
				f.expect("select count(*)=1 from correlation_state where group_key<>'0'")
			}
			f.sql("update hosts set name='db-01';update items set hostid=(select hostid from hosts)")
			f.check(f.AddTriggerFunction(t.Context(), f.tr, f.item, "last"))
			r := f.recoverOpening(o)
			f.next(false)
			f.expectRoutes(r, true, f.action)
		})
	}
}
