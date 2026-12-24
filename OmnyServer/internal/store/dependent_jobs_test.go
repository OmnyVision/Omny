package store

import (
	"fmt"
	"slices"
	"testing"
)

func TestDependentClaimCost(t *testing.T) {
	p := trendTestStore(t)
	migrationExec(t, p, `
 INSERT INTO dependent_inputs(source_id,clock,ns,value_type,payload,path,remaining)
 SELECT 1,100,i,0,'{}',ARRAY[1],1 FROM generate_series(1,10001) i;
 INSERT INTO dependent_work(input_id,target_id,rule_version,available_at)
 SELECT input_id,CASE WHEN input_id=10001 THEN 5 ELSE 2 END,0,
        CASE WHEN input_id=1 THEN now()+interval '256 seconds' ELSE now() END
 FROM dependent_inputs ORDER BY input_id;
 ANALYZE dependent_inputs;
 ANALYZE dependent_work`)
	// Count page accesses rather than wall time. One probe per waiting row
	// would already require at least 10,000 accesses to the order index.
	pages, _ := measureClaim(t, p)
	t.Logf("page accesses for two targets with a 10,000-row backlog: %d", pages)
	if pages == 0 || pages >= 1000 {
		t.Fatalf("unexpected claim cost: %d pages", pages)
	}
}

func measureClaim(t *testing.T, p *Postgres) (int, float64) {
	t.Helper()
	var plans []struct {
		Millis float64 `json:"Execution Time"`
		Plan   struct {
			Rows  int `json:"Actual Rows"`
			Hits  int `json:"Shared Hit Blocks"`
			Reads int `json:"Shared Read Blocks"`
		}
	}
	if err := p.pool.QueryRow(t.Context(), "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+claimDependentSQL).Scan(&plans); err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || plans[0].Plan.Rows != 1 {
		t.Fatalf("expected one independent job: %+v", plans)
	}
	pages := plans[0].Plan.Hits + plans[0].Plan.Reads
	return pages, plans[0].Millis
}

func TestDependentClaimScaling(t *testing.T) {
	for _, profile := range []string{"ready", "delayed"} {
		for _, n := range []int{101, 10001, 50001} {
			t.Run(fmt.Sprintf("%s/%d", profile, n), func(t *testing.T) {
				p := trendTestStore(t)
				migrationExec(t, p, `insert into dependent_inputs(source_id,clock,ns,value_type,payload,path,remaining)
 select 1,100,i,0,'{}',array[1],1 from generate_series(1,$1::int) i`, n)
				migrationExec(t, p, `insert into dependent_work(input_id,target_id,rule_version,available_at)
 select input_id,case when $1 then input_id when input_id=$2 then 5 else 2 end,0,
 case when not $1 and input_id=1 then now()+interval '256 seconds' else now() end
 from dependent_inputs order by input_id`, profile == "ready", n)
				migrationExec(t, p, "analyze dependent_inputs; analyze dependent_work")
				var pages []int
				var times []float64
				for range 5 {
					count, ms := measureClaim(t, p)
					pages = append(pages, count)
					times = append(times, ms)
				}
				slices.Sort(pages)
				slices.Sort(times)
				t.Logf("%s n=%d median pages=%d SQL=%.3f ms", profile, n, pages[2], times[2])
				if pages[0] == 0 || pages[4] >= 1000 {
					t.Errorf("unexpected claim costs: %v pages", pages)
				}
			})
		}
	}
}
