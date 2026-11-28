package monitoring

import (
	"testing"

	"omny.dev/server/internal/model"
)

// BenchmarkCompute измеряет стоимость расчёта freshness/availability для 50k элементов.
// Это горячий путь /monitoring/summary и /hosts с фильтрами.
func BenchmarkCompute(b *testing.B) {
	now := int64(1_000_000)
	items := make([]model.ItemWithState, 0, 50_000)
	for i := 0; i < 50_000; i++ {
		items = append(items, model.ItemWithState{
			ItemID:    uint64(i + 1),
			HostID:    uint64(i/5 + 1),
			Key:       "system.cpu.util",
			Delay:     "30",
			Status:    0,
			LastClock: now - int64(i%100),
		})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Compute(now, items)
	}
}
