package history

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"omny.dev/server/internal/store"
)

func BenchmarkDependent(b *testing.B) {
	for _, n := range []int{0, 1, 2, 8} {
		b.Run(fmt.Sprintf("outputs_%d", n), func(b *testing.B) {
			s := newSeries(b)
			if n < 2 {
				s.exec("delete from items where itemid>$1", 1+n)
			}
			if n == 8 {
				s.exec("insert into items(hostid,name,key_,type,master_itemid) select 1,'branch','d'||i,18,1 from generate_series(1,6)i")
			}
			var ack, drain []time.Duration
			const batch = 10
			b.ResetTimer()
			for i := range b.N {
				samples := make([]store.Sample, batch)
				for j := range samples {
					samples[j] = s.point(fmt.Sprint(i*batch+j), int64(j), "21")
				}
				start := time.Now()
				s.write(samples...)
				ack = append(ack, time.Since(start))
				if n != 0 {
					s.drain()
				}
				drain = append(drain, time.Since(start))
			}
			b.StopTimer()
			s.expect("select count(*)=$1 from history where itemid=1", b.N*batch)
			for name, values := range map[string][]time.Duration{"ack": ack, "end": drain} {
				slices.Sort(values)
				for _, p := range []int{50, 95, 99} {
					b.ReportMetric(float64(values[(len(values)*p-1)/100].Microseconds()), fmt.Sprintf("%s-p%d-us", name, p))
				}
			}
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			b.ReportMetric(float64(mem.HeapAlloc), "heap-B")
			b.ReportMetric(float64(runtime.NumGoroutine()), "goroutines")
			b.ReportMetric(float64(s.pg.PoolStats().WaitCount), "pool-waits")
			b.ReportMetric(float64(batch*b.N)/b.Elapsed().Seconds(), "A/s")
			var outputs int
			s.check(s.db.QueryRow(s.ctx, "select count(*) from history where itemid<>1").Scan(&outputs))
			if outputs != b.N*batch*n {
				b.Fatalf("got %d outputs, expected %d", outputs, b.N*batch*n)
			}
			b.ReportMetric(float64(outputs)/b.Elapsed().Seconds(), "outputs/s")
		})
	}
}
