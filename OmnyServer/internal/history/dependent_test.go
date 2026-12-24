package history

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

type series struct {
	testing.TB
	ctx   context.Context
	db    *pgx.Conn
	pg    *store.Postgres
	dsn   string
	clock int64
}

func (s *series) check(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

func (s *series) exec(q string, args ...any) {
	s.Helper()
	_, err := s.db.Exec(s.ctx, q, args...)
	s.check(err)
}

func (s *series) expect(q string, args ...any) {
	s.Helper()
	var ok bool
	s.check(s.db.QueryRow(s.ctx, q, args...).Scan(&ok))
	if !ok {
		s.Fatalf("expected %s %v", q, args)
	}
}

func (s *series) connect() *store.Postgres {
	p, err := store.NewPostgres(s.ctx, s.dsn)
	s.check(err)
	s.Cleanup(p.Close)
	return p
}

func newSeries(t testing.TB) *series {
	dsn := os.Getenv("OMNY_TREND_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable TimescaleDB")
	}
	s := &series{TB: t, ctx: t.Context(), clock: time.Now().Unix() - 1200}
	var err error
	s.db, err = pgx.Connect(s.ctx, dsn)
	s.check(err)
	schema := fmt.Sprintf("series_%d", time.Now().UnixNano())
	s.exec("create schema " + schema)
	t.Cleanup(func() {
		ctx := context.Background()
		defer s.db.Close(ctx)
		_, err := s.db.Exec(ctx, "drop schema "+schema+" cascade")
		if err != nil {
			t.Error(err)
		}
	})
	s.exec("set search_path=" + schema + ",public")
	s.dsn = dsn + " search_path=" + schema + ",public"
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		s.dsn = dsn + sep + "search_path=" + schema + ",public"
	}
	s.pg = s.connect()
	s.exec(`insert into hosts(name) values('demo');insert into items(hostid,name,key_,type,master_itemid) values(1,'A','a',2,null),(1,'B','b',18,1),(1,'C','c',18,2)`)
	return s
}

func (s *series) point(id string, ns int64, value string) store.Sample {
	return LocalSample("test", id, model.HistoryValue{ItemID: 1, Clock: s.clock, NS: ns, Value: value})
}

func (s *series) write(samples ...store.Sample) {
	s.Helper()
	batch := "batch"
	if samples[0].ID == "" {
		batch = ""
	}
	r, err := NewWriter(s.pg, zerolog.Nop()).Write(s.ctx, batch, samples)
	s.check(err)
	if r.Processed != int64(len(samples)) || r.Response != "success" || (batch != "" && len(r.Results) != len(samples)) {
		s.Fatal(r)
	}
	for _, v := range r.Results {
		if v.Status != "stored" {
			s.Fatal(v)
		}
	}
}

func (s *series) snapshot(n int, factor int) {
	s.Helper()
	var rows string
	s.check(s.db.QueryRow(s.ctx, `select jsonb_agg(h order by itemid,clock,ns)::text from history h`).Scan(&rows))
	s.Log(rows)
	s.expect("select count(*)=$1 from history where itemid=1", n)
	for _, id := range []int{2, 3} {
		var equal bool
		s.check(s.db.QueryRow(s.ctx, `with a as(select clock,ns,value*$2::float8 from history where itemid=1), b as(select clock,ns,value from history where itemid=$1)
 select not exists((table a except all table b) union all (table b except all table a))`, id, factor).Scan(&equal))
		if !equal {
			s.Errorf("different series for %d", id)
		}
	}
}

func TestDependentChain(t *testing.T) {
	for _, factor := range []int{1, 2} {
		t.Run(fmt.Sprint(factor), func(t *testing.T) {
			s := newSeries(t)
			if factor == 2 {
				s.exec(`update items set preprocessing='[{"type":0,"params":"2"}]' where itemid=2`)
			}
			a := s.point("a1", 123456789, "21")
			s.write(a)
			s.drain()
			s.snapshot(1, factor)
			s.write(a)
			s.pg.Close()
			s.pg = s.connect()
			s.drain()
			s.snapshot(1, factor)
			s.write(s.point("a2", 200000000, "21"), s.point("a3", 300000000, "21"))
			s.drain()
			s.snapshot(3, factor)
			s.write(s.point("a4", 0, "21"), s.point("a5", 0, "21"))
			s.drain()
			s.snapshot(5, factor)
		})
	}
}

func (s *series) drain() {
	s.Helper()
	ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
	defer cancel()
	for {
		ok, err := s.pg.ProcessDependent(ctx)
		s.check(err)
		if !ok {
			break
		}
	}
	s.expect("select not exists(select from dependent_work where outcome is null)")
}

func (s *series) step() {
	s.Helper()
	ok, err := s.pg.ProcessDependent(s.ctx)
	s.check(err)
	if !ok {
		s.Fatal("missing edge")
	}
}

func TestDependentLineage(t *testing.T) {
	s := newSeries(t)
	s.exec("insert into items(hostid,name,key_,type,master_itemid) values(1,'D','d',18,1)")
	a := s.point("one", 0, "21")
	s.write(a)
	s.expect("select count(*)=2 and count(distinct input_id)=1 from dependent_work")
	s.exec("delete from history where itemid=1")
	s.drain()
	s.expect(`select count(*)=1 from dependent_inputs a join dependent_work b using(input_id)
 join dependent_inputs child on (child.parent_input,child.source_id)=(b.input_id,b.target_id)
 join dependent_work c on c.input_id=child.input_id
 where a.sample_id='one' and b.target_id=2 and c.target_id=3 and c.outcome='stored'`)
	s.expect("select count(*)=3 and bool_and(value=21 and sample_id is null) from history")
	s.expect("select bool_and(payload is null and path is null and remaining=0) from dependent_inputs")
	s.exec("delete from history where itemid=2")
	s.write(a)
	s.drain()
	s.expect("select count(*)=2 from history")
	s.expect("select (select count(*) from ingest_receipts)=1 and (select count(*) from sample_owners)=1")
	s.clock -= 7200
	s.write(s.point("late", 999999999, "21"))
	s.drain()
	s.expect("select count(*)=4 and min(last_clock)=$1 and max(last_clock)=$1 from item_state", s.clock+7200)
	s.expect("select count(*)=8 and sum(samples)=8 from trend_hour_counts")
	s.expect("select count(*)=8 from trend_work")
	s.expect("select count(*)=8 from ingest_jobs")
}

func TestDependentAssignment(t *testing.T) {
	s := newSeries(t)
	s.exec(`insert into hosts(name,proxyid) values('proxied',1);
 update items set hostid=2 where itemid=1;
 insert into items(hostid,name,key_,type,master_itemid) values(1,'D','d',2,null),(2,'remote','e',18,1),(null,'tmpl','f',18,1);
 update items set preprocessing='[{"type":5}]' where itemid=2`)
	a := s.point("id", 1, "10")
	s.write(a)
	s.drain()
	s.expect("select count(*)=3 from history")
	s.write(s.point("pending", 2, "20"))
	s.exec("update items set master_itemid=4 where itemid=2")
	s.drain()
	s.write(a)
	d := s.point("new", 1, "10").Value
	d.ItemID = 4
	s.write(LocalSample("test", "new", d))
	s.drain()
	out, err := s.pg.CommitSamples(s.ctx, []store.Sample{LocalSample("test", "id", d), s.point("id", 1, "11")})
	s.check(err)
	for _, r := range out {
		if r.Reason != "sample_id_conflict" {
			t.Fatal(r)
		}
	}
	s.expect("select count(*)=2 and min(value)=10 and max(value)=10 from history where itemid=2")
	s.expect("select count(distinct rule_version)=2 and count(*) filter(where outcome='changed')=1 from dependent_work where target_id=2")
	s.exec("update hosts set status=1 where hostid=1")
	s.write(LocalSample("test", "disabled", d))
	s.expect("select count(*)=0 from dependent_inputs where sample_id='disabled'")
}

func TestDependentState(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set preprocessing='[{"type":5}]' where itemid=2;
 insert into items(hostid,name,key_,type,master_itemid,preprocessing) values
 (1,'rate','r',18,1,'[{"type":6}]'),(1,'throttle','t',18,1,'[{"type":9,"params":"30"}]'),
 (1,'bad','v',18,1,'[{"type":10,"params":"range:0:1"}]'),
 (1,'fallback','f',18,1,'[{"type":10,"params":"range:0:1"},{"type":11,"params":"8"}]')`)
	a := s.point("a", 1, "100")
	s.write(a, s.point("b", 2, "150"))
	s.write(a)
	s.clock -= 10
	s.write(s.point("c", 3, "120"))
	s.clock += 20
	s.write(s.point("d", 4, "160"))
	s.drain()
	s.expect("select array_agg(value order by ns)=array[100,50,-30,40]::float8[] from history where itemid=2")
	s.expect("select array_agg(value order by ns)=array[0,0,0,2]::float8[] from history where itemid=4")
	s.expect("select count(*)=1 from history where itemid=5")
	s.expect("select count(*)=0 from history where itemid=6")
	s.expect("select count(*)=4 and min(value)=8 and max(value)=8 from history where itemid=7")
	s.expect("select count(*)=3 from dependent_work where outcome='dropped'")
	s.expect("select version=4 and last_value='160' from preprocessing_state where item_id=2")
}

func TestDependentTypes(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=3 where itemid=1;
 update items set preprocessing='[{"type":0,"params":"0.5"}]' where itemid=2;
 update items set value_type=3 where itemid=3`)
	input := s.point("u", 999999999, "42").Value
	input.ValueType = 3
	s.write(LocalSample("test", "u", input))
	s.drain()
	s.expect("select itemid=2 and value=21 and ns=999999999 from history")
	s.expect("select count(*)=1 from history_uint where itemid=3 and value=21")
	s.exec(`update items set value_type=1 where itemid=1;
 update items set preprocessing='[{"type":1,"params":"$.x"}]' where itemid=2`)
	input.ValueType = 1
	input.Value = `{"x":33}`
	input.NS = 0
	s.write(LocalSample("test", "str", input))
	s.drain()
	s.expect("select count(*)=1 from history_str")
	s.expect("select count(*)=1 from history where itemid=2 and value=33 and ns=0")
	s.exec(`update items set value_type=2,preprocessing='[]' where itemid in (1,2);
 update items set value_type=4 where itemid=3`)
	input.ValueType = 2
	input.Value = "λ string"
	input.Timestamp = 7
	input.Source = "test"
	input.Severity = 2
	input.LogEventID = 9
	s.write(LocalSample("test", "log", input))
	s.drain()
	s.expect("select count(*)=2 and bool_and(timestamp=7 and source='test' and severity=2 and logeventid=9) from history_log")
	s.expect("select itemid=3 and value='λ string' from history_text")
	s.exec("update items set value_type=0 where itemid=2")
	input.Value = ""
	s.write(LocalSample("test", "blank", input))
	s.drain()
	s.expect("select count(*)=1 from dependent_work where outcome='invalid_value'")
	input.NS = 1000000000
	out, err := s.pg.CommitSamples(s.ctx, []store.Sample{LocalSample("test", "invalid", input)})
	s.check(err)
	if out[0].Reason != "invalid_value" {
		t.Fatal(out)
	}
	s.expect("select count(*)=1 from history_text")
}

func TestDependentGraph(t *testing.T) {
	s := newSeries(t)
	s.exec(`insert into items(hostid,name,key_,type,master_itemid)
 select 1,'link','link'||i,18,i-1 from generate_series(4,18)i`)
	s.write(s.point("chain", 0, "21"))
	s.drain()
	s.expect("select count(*)=17 and max(itemid)=17 from history")
	s.expect("select outcome='depth' from dependent_work where target_id=18")
	s.exec("delete from items where itemid>3")
	for i, parent := range []string{"1", "2", "3", "null", "9999"} {
		s.exec("update items set type=18, master_itemid=" + parent + " where itemid=1")
		s.write(s.point(fmt.Sprint(i), 0, "21"))
		s.drain()
	}
	s.expect("select count(*)=4 from dependent_work where outcome='cycle'")
	s.expect("select count(*)=2 from dependent_work where outcome='invalid_source'")
	s.expect("select count(*)=1 from history where itemid=2")
}

func TestDependentBacklog(t *testing.T) {
	s := newSeries(t)
	s.exec(`insert into items(hostid,name,key_,type,master_itemid) values
 (1,'other','other',2,null),(1,'sibling','sibling',18,1),(1,'branch','branch',18,4);
 alter table ingest_jobs add constraint fail check(itemid<>2) not valid`)
	var batch []store.Sample
	for i := range 30 {
		a := s.point(fmt.Sprint(i), int64(i), "21")
		d := a.Value
		d.ItemID = 4
		batch = append(batch, a, LocalSample("test", "d"+a.ID, d))
	}
	s.write(batch...)
	s.expect("select count(*)=90 from dependent_work")
	start := time.Now()
	for range 61 {
		s.step()
	}
	s.expect("select count(*)=60 from history where itemid in (5,6)")
	s.expect("select count(*)=30 from dependent_work where target_id=2 and outcome is null")
	var age float64
	s.check(s.db.QueryRow(s.ctx, "select extract(epoch from clock_timestamp()-min(created_at))::float8 from dependent_work where outcome is null").Scan(&age))
	s.exec("alter table ingest_jobs drop constraint fail;update dependent_work set available_at=now() where outcome is null")
	resume := time.Now()
	s.drain()
	var size, indexes, waiting int64
	s.check(s.db.QueryRow(s.ctx, `select pg_total_relation_size('dependent_work')+pg_total_relation_size('dependent_inputs'),
 pg_indexes_size('dependent_work')+pg_indexes_size('dependent_inputs'),(select count(*) from pg_locks where not granted)`).Scan(&size, &indexes, &waiting))
	t.Log("backlog 90, remaining 30, oldest seconds", age, "drain 60", time.Since(resume), "total", time.Since(start), "bytes", size, "indexes", indexes, "waiting", waiting, "pool", s.pg.PoolStats())
	s.expect("select count(*)=120 and bool_and(outcome='stored') from dependent_work")
	s.expect("select count(*)=180 from history")
}

func TestDependentInvalidText(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=4;
 update items set preprocessing='[{"type":1,"params":"$.x"},{"type":9,"params":"30"}]' where itemid=2`)
	bad := s.point("bad", 12, `{"x":"a\u0000b"}`)
	good := s.point("good", 34, `{"x":"valid"}`)
	bad.Value.ValueType, good.Value.ValueType = model.ValueTypeText, model.ValueTypeText
	good.Value.Clock += 60
	s.write(bad, good)
	s.step()
	s.pg.Close()
	s.pg = s.connect()
	s.expect("select not exists(select from preprocessing_state)")
	s.expect("select outcome is not distinct from 'invalid_value' and attempt=1 from dependent_work order by input_id limit 1")
	s.drain()
	s.write(bad, good)
	s.drain()
	s.expect("select count(*)=2 from history_text where itemid=1")
	s.expect("select count(*)=2 and count(distinct itemid)=2 and bool_and(value='valid' and clock=$1 and ns=34) from history_text where itemid in (2,3)", good.Value.Clock)
	s.expect("select count(*)=1 and bool_and(version=1) from preprocessing_state")
}

func TestDependentEmptyThrottle(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=4;
 update items set preprocessing='[{"type":9,"params":"30"}]' where itemid=2`)
	for _, offset := range []int64{0, 1, 30} {
		a := s.point(fmt.Sprint(offset), offset, "valid")
		a.Value.ValueType = model.ValueTypeText
		a.Value.Clock += offset
		if offset == 0 {
			a.Value.Value = ""
		}
		s.write(a)
		s.drain()
		if offset == 0 {
			s.pg.Close()
			s.pg = s.connect()
		}
	}
	s.expect("select count(*)=3 from history_text where itemid=1")
	for _, id := range []int{2, 3} {
		s.expect("select count(*)=2 and count(*) filter(where value='' and clock=$2 and ns=0)=1 and count(*) filter(where value='valid' and clock=$2+30 and ns=30)=1 from history_text where itemid=$1", id, s.clock)
	}
	s.expect("select count(*)=5 and count(*) filter(where target_id=2 and outcome='dropped')=1 and count(*) filter(where target_id=3)=2 from dependent_work")
}

func TestDependentBlockedHead(t *testing.T) {
	s := newSeries(t)
	s.exec(`insert into items(hostid,name,key_,type,master_itemid) values
 (1,'E','e',2,null),(1,'F','f',18,4);
 update items set preprocessing='[{"type":5}]' where itemid=2`)
	const n = 32
	batch := make([]model.HistoryValue, n)
	for i := range batch {
		batch[i] = model.HistoryValue{ItemID: 1, Clock: s.clock, NS: int64(i), Value: fmt.Sprint(i + 1)}
	}
	s.check(s.pg.InsertHistory(s.ctx, batch))
	s.exec("update dependent_work set available_at=now()+interval '256 seconds' where input_id=1")
	for _, locked := range []bool{false, true} {
		if locked {
			s.exec("update dependent_work set available_at=now() where input_id=1")
			s.exec("begin;select from dependent_work where input_id=1 for update")
		}
		for i := range 5 {
			s.check(s.pg.InsertHistory(s.ctx, []model.HistoryValue{{ItemID: 4, Clock: s.clock, NS: int64(i), Value: "7"}}))
			s.step()
		}
		if locked {
			s.exec("rollback")
		}
		s.expect("select count(*)=$1 and bool_and(attempt=0 and outcome is null) from dependent_work where target_id=2", n)
	}
	s.expect("select count(*)=10 from history where itemid=5")
	s.drain()
	for _, id := range []int{2, 3} {
		s.expect("select count(*)=$2 and count(distinct ns)=$2 and min(ns)=0 and max(ns)=$2-1 and bool_and(value=1) from history where itemid=$1", id, n)
	}
}

func TestDependentUintDelta(t *testing.T) {
	for _, tc := range []struct {
		name         string
		inputs, want []int64
	}{
		{"above float precision", []int64{9007199254740992, 9007199254740993, 9007199254740994}, []int64{9007199254740992, 1, 1}},
		{"bigint boundary", []int64{9223372036854775806, 9223372036854775807}, []int64{9223372036854775806, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeries(t)
			s.exec(`update items set value_type=3;
 update items set preprocessing='[{"type":5}]' where itemid=2`)
			for i, v := range tc.inputs {
				a := s.point(fmt.Sprint(i), int64(i+1), fmt.Sprint(v)).Value
				a.Clock += int64(i)
				a.ValueType = model.ValueTypeUint
				s.write(LocalSample("test", fmt.Sprint(i), a))
				s.drain()
			}
			for _, id := range []int{2, 3} {
				var got []int64
				s.check(s.db.QueryRow(s.ctx, "select array_agg(value order by clock,ns) from history_uint where itemid=$1", id).Scan(&got))
				if !slices.Equal(got, tc.want) {
					t.Errorf("item %d: got %v want %v", id, got, tc.want)
				}
				s.expect("select count(*)=$2 and bool_and(clock=$3::bigint+ns-1) and count(distinct ns)=$2 and min(ns)=1 and max(ns)=$2 from history_uint where itemid=$1", id, len(tc.want), s.clock)
			}
			s.expect("select count(*)=$1 and bool_and(outcome='stored' and attempt=1) from dependent_work", len(tc.want)*2)
		})
	}
}

func TestDependentCounterReset(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=3 where itemid=1;
 update items set preprocessing='[{"type":5}]' where itemid=2;
 insert into items(hostid,name,key_,type,master_itemid,value_type,preprocessing) values
 (1,'uint','uint',18,1,3,'[{"type":5}]'),(1,'rate','rate',18,1,0,'[{"type":6}]')`)
	for i, v := range []string{"9007199254740993", "9007199254740992", "9007199254740994"} {
		a := s.point(fmt.Sprint(i), int64(i), v).Value
		a.Clock += int64(i * 2)
		a.ValueType = model.ValueTypeUint
		s.write(LocalSample("test", fmt.Sprint(i), a))
		s.drain()
	}
	s.expect("select count(*)=2 and bool_and(value=-1) from history where itemid in (2,3) and ns=1")
	s.expect("select array_agg(value order by ns)=array[0,-0.5,1]::float8[] from history where itemid=5")
	s.expect("select array_agg(value order by ns)=array[9007199254740993,1]::bigint[] from history_uint where itemid=4")
	s.expect("select count(*)=1 from dependent_work where target_id=4 and outcome='invalid_value'")
}

func TestDependentRepeatedSteps(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		want       []float64
	}{
		{"delta", `[{"type":5},{"type":5}]`, []float64{100, -95, 5}},
		{"throttling", `[{"type":9,"params":"30"},{"type":9,"params":"60"}]`, []float64{100, 105, 115}},
		{"rate", `[{"type":6},{"type":6}]`, []float64{0, float64(5.0/60) / 60, (float64(10.0/60) - float64(5.0/60)) / 60}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeries(t)
			s.exec("update items set preprocessing=$1 where itemid=2", tc.rule)
			for i, v := range []string{"100", "105", "115"} {
				a := s.point(fmt.Sprint(i), int64(i), v)
				a.Value.Clock += int64(60 * i)
				s.write(a)
				s.drain()
				s.pg.Close()
				s.pg = s.connect()
				s.write(a)
				s.drain()
				if i == 0 && tc.name == "throttling" {
					early := s.point("too-early", 10, "104")
					early.Value.Clock += 40
					s.write(early)
					s.drain()
					s.expect("select count(*)=1 from dependent_work where outcome='dropped'")
				}
				s.expect("select count(*)=2 and bool_and(version=$1 and last_timestamp=$2) from preprocessing_state where item_id=2", i+1, a.Value.Clock)
			}
			for _, id := range []int{2, 3} {
				var got []float64
				s.check(s.db.QueryRow(s.ctx, "select array_agg(value order by clock) from history where itemid=$1", id).Scan(&got))
				if !slices.Equal(got, tc.want) {
					t.Fatalf("item %d: got %v want %v", id, got, tc.want)
				}
			}
			s.expect("select count(*)=6 from dependent_work where outcome='stored'")
		})
	}
}

func TestDependentStepReorder(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set preprocessing='[{"type":5},{"type":0,"params":"2"},{"type":5}]' where itemid=2;
 insert into preprocessing_state(item_id,state_key,last_value,last_timestamp,version) values (2,'dependent:delta','42',10,1)`)
	s.write(s.point("a", 0, "100"))
	s.drain()
	s.expect("select value=200 from history where itemid=2")
	s.exec(`update items set preprocessing='[{"type":0,"params":"2"},{"type":5},{"type":5}]' where itemid=2`)
	s.expect("select not exists(select from preprocessing_state where item_id=2)")
	s.write(s.point("b", 1, "105"))
	s.drain()
	s.expect("select count(*)=2 and bool_and(value=210) from history where itemid in (2,3) and ns=1")
	s.expect("select count(*)=2 and bool_and(version=1) from preprocessing_state where item_id=2")
}

func TestDependentLockedPrefix(t *testing.T) {
	s := newSeries(t)
	s.exec(`delete from items where itemid=3;
 insert into items(hostid,name,key_,type,master_itemid)
 select 1,'branch','extra'||i,18,1 from generate_series(1,16) i`)
	s.write(s.point("first", 1, "10"), s.point("next", 2, "20"))
	s.exec(`begin;select from dependent_work where input_id=1 and target_id<>19 for update`)
	s.step()
	s.expect("select count(*)=1 and bool_and(itemid=19 and ns=1) from history where itemid<>1")
	s.exec("rollback")
	s.drain()
	s.expect("select count(*)=34 and bool_and(attempt=1 and outcome='stored') from dependent_work")
	s.expect("select count(distinct (itemid,ns))=34 from history where itemid<>1")
}
