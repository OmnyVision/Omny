package poller

import (
	"context"

	"omny.dev/server/internal/model"
)

// CollectResult — результат сбора одного значения.
type CollectResult struct {
	Value      string
	ValueType  int
	Timestamp  int64
	Retryable  bool
	ErrorClass string // "network" | "timeout" | "config" | "eval" | "credentials"
}

// Collector — источник сбора для конкретного типа элемента.
type Collector interface {
	Type() int
	Collect(ctx context.Context, item model.Item, host model.Host) (CollectResult, error)
}

// HistoryReader — минимальный доступ к хранилищу истории/конфигурации,
// нужный calculated/aggregate/dependent коллекторам.
type HistoryReader interface {
	QueryHistory(ctx context.Context, itemIDs []uint64, from, till int64) ([]model.HistoryValue, error)
	ListItems(ctx context.Context) ([]model.Item, error)
	GetItem(ctx context.Context, id uint64) (model.Item, error)
}

// Registry — реестр коллекторов по типу элемента.
type Registry struct {
	collectors map[int]Collector
}

// NewRegistry создаёт реестр из списка коллекторов.
func NewRegistry(collectors ...Collector) *Registry {
	r := &Registry{collectors: map[int]Collector{}}
	for _, c := range collectors {
		r.collectors[c.Type()] = c
	}
	return r
}

// Get возвращает коллектор по типу элемента.
func (r *Registry) Get(t int) (Collector, bool) {
	c, ok := r.collectors[t]
	return c, ok
}
