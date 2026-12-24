package store

import "testing"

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
	var plans []struct {
		Plan struct {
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
	t.Logf("page accesses for two targets with a 10,000-row backlog: %d", pages)
	if pages == 0 || pages >= 1000 {
		t.Fatalf("unexpected claim cost: %d pages", pages)
	}
}
