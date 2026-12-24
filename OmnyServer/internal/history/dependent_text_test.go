package history

import (
	"fmt"
	"testing"

	"omny.dev/server/internal/model"
)

func (s *series) textPoint(id, value string, offset, ns int64) {
	s.Helper()
	v := s.point(id, ns, value).Value
	v.Clock += offset
	v.ValueType = model.ValueTypeText
	a := LocalSample("test", id, v)
	s.write(a)
	s.drain()
	s.pg.Close()
	s.pg = s.connect()
	s.write(a)
	s.drain()
}

func TestDependentTextRate(t *testing.T) {
	for _, source := range []struct{ name, rule, format string }{
		{"json", `[{"type":1,"params":"$.x"},{"type":6}]`, `{"x":"%s"}`},
		{"prometheus", `[{"type":8,"params":"requests_total"},{"type":6}]`, "requests_total %s"},
	} {
		for _, first := range []string{"NaN", "+Inf", "-Inf", "error"} {
			t.Run(source.name+"/"+first, func(t *testing.T) {
				s := newSeries(t)
				s.exec("update items set value_type=4 where itemid=1")
				s.exec("update items set preprocessing=$1 where itemid=2", source.rule)
				for i, v := range []string{first, "100", "105", "120"} {
					s.textPoint(fmt.Sprint(i), fmt.Sprintf(source.format, v), int64(i), int64(i+1))
					if i == 0 {
						s.expect("select not exists(select from preprocessing_state) and not exists(select from history)")
					}
				}
				s.expect("select count(*)=4 from history_text where itemid=1")
				s.expect(`select count(*)=7 and count(*) filter(where outcome='invalid_rule' and target_id=2)=1
 and count(*) filter(where outcome='stored')=6 and bool_and(attempt=1) from dependent_work`)
				for _, id := range []int{2, 3} {
					s.expect(`select array_agg(value order by clock)=array[0,5,15]::float8[]
 and array_agg(clock-$2::bigint order by clock)=array[1,2,3]::bigint[]
 and array_agg(ns order by clock)=array[2,3,4] from history where itemid=$1`, id, s.clock)
				}
				s.expect("select version=3 and last_value='120' from preprocessing_state where state_key='dependent:delta_per_second'")
			})
		}
	}
}

func TestDependentRateRecovery(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=4 where itemid=1;
 update items set preprocessing='[{"type":6}]' where itemid=2`)
	for i, bad := range []string{"NaN", "+Inf", "-Inf"} {
		start := int64(i * 10)
		s.exec(`insert into preprocessing_state(item_id,state_key,last_value,last_timestamp,version)
 values(2,'dependent:delta_per_second',$1,$2,1)
 on conflict (item_id,state_key) do update set last_value=excluded.last_value,last_timestamp=excluded.last_timestamp,version=1`, bad, s.clock+start-1)
		s.textPoint("reset"+bad, "100", start, 1)
		for j, offset := range []int64{-1, 0, 1} {
			s.textPoint(fmt.Sprintf("%s-%d", bad, j), bad, start+offset, int64(2+j))
		}
		s.expect("select last_value='100' and last_timestamp=$1 and version=2 from preprocessing_state where item_id=2", s.clock+start)
		s.textPoint("next"+bad, "110", start+2, 5)
		for _, id := range []int{2, 3} {
			s.expect("select array_agg(value order by clock)=array[0,5]::float8[] from history where itemid=$1 and clock>=$2", id, s.clock+start)
		}
	}
	s.expect("select count(*)=9 from dependent_work where outcome='invalid_rule'")
}

func TestDependentJSONInteger(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		values, want []int64
	}{
		{"number", `{"x":%d}`, []int64{9007199254740992, 9007199254740993, 9007199254740994}, []int64{9007199254740992, 1, 1}},
		{"string", `{"x":"%d"}`, []int64{9007199254740992, 9007199254740993, 9007199254740994}, []int64{9007199254740992, 1, 1}},
		{"bigint", `{"x":%d}`, []int64{9223372036854775806, 9223372036854775807}, []int64{9223372036854775806, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSeries(t)
			s.exec(`update items set value_type=4 where itemid=1;
 update items set value_type=3 where itemid in (2,3);
 update items set preprocessing='[{"type":1,"params":"$.x"},{"type":5}]' where itemid=2`)
			for i, v := range tc.values {
				s.textPoint(fmt.Sprint(i), fmt.Sprintf(tc.format, v), 0, int64(i+1))
			}
			s.expect("select count(*)=$1 from history_text", len(tc.values))
			for _, id := range []int{2, 3} {
				s.expect(`select array_agg(value order by ns)=$2::bigint[] and bool_and(clock=$3)
 and count(distinct ns)=$4 and min(ns)=1 and max(ns)=$4 from history_uint where itemid=$1`, id, tc.want, s.clock, len(tc.want))
			}
			s.expect("select count(*)=$1 and bool_and(outcome='stored' and attempt=1) from dependent_work", len(tc.values)*2)
		})
	}
}
