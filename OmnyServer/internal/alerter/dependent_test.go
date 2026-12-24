package alerter

import (
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
	"omny.dev/server/internal/trigger"
)

func TestDependentTrigger(t *testing.T) {
	f := recoveryFixture(t)
	a := f.number("insert into items(hostid,name,key_,type) values(1,'parent','a',2) returning itemid")
	f.sql("update items set type=18, master_itemid=$1 where itemid=$2", a, f.item)
	f.sql("update triggers set expression='{h:k.last()}>0';update action_operations set userid=(select userid from user_media)")
	c := cache.New()
	f.check(c.Reload(t.Context(), f.Postgres))
	engine := trigger.NewEngine(f.Postgres, c, zerolog.Nop())
	now := time.Now().Unix() - 2
	for i, value := range []string{"1", "0"} {
		sample := history.LocalSample("test", "sample"+value, model.HistoryValue{ItemID: a, Clock: now + int64(i), Value: value})
		for pass := 0; pass < 2; pass++ {
			out, err := f.CommitSamples(t.Context(), []store.Sample{sample})
			f.check(err)
			if out[0].Duplicate != (pass == 1) {
				t.Fatal(out)
			}
			ok, err := f.ProcessDependent(t.Context())
			f.check(err)
			if ok != (pass == 0) {
				t.Fatal(ok)
			}
		}
		f.expect("select count(*)=1 from ingest_jobs where itemid=$1", f.item)
		f.ingest(engine)
		f.next(false)
		f.expectRoutes(f.number("select max(eventid) from events"), i == 1, f.action)
		if len(f.receive()) != 1 {
			t.Fatal("delivery count")
		}
	}
	f.expect("select count(*)=1 and min(r_eventid)>0 from problem")
	f.expect("select count(*)=2 from events")
	f.expect("select count(*)=2 from alerts")
	f.expect("select last_clock=$2 from item_state where itemid=$1", f.item, now+1)
}
