package poller

import (
	"context"
	"errors"
	"time"

	"omny.dev/server/internal/model"
)

// maxDependentDepth — максимальная глубина цепочки dependent-элементов.
const maxDependentDepth = 16

// DependentCollector реализует тип элемента 18 (dependent).
// Значение берётся из master-элемента (item.MasterItemID).
type DependentCollector struct {
	reader HistoryReader
}

func NewDependentCollector(reader HistoryReader) *DependentCollector {
	return &DependentCollector{reader: reader}
}

func (c *DependentCollector) Type() int { return model.ItemTypeDependent }

func (c *DependentCollector) Collect(ctx context.Context, item model.Item, _ model.Host) (CollectResult, error) {
	if item.MasterItemID == nil {
		return CollectResult{ErrorClass: "config"}, errors.New("dependent item requires master_item_id")
	}
	// Защита от циклов и ограничение глубины: идём по master_item_id до
	// элемента, который не является dependent (или до лимита глубины).
	master, err := c.resolveMaster(ctx, *item.MasterItemID)
	if err != nil {
		return CollectResult{ErrorClass: "config"}, err
	}
	now := time.Now().Unix()
	hist, err := c.reader.QueryHistory(ctx, []uint64{master.ItemID}, now-3600, now)
	if err != nil {
		return CollectResult{ErrorClass: "eval"}, err
	}
	if len(hist) == 0 {
		return CollectResult{ErrorClass: "eval"}, errors.New("master item has no data")
	}
	last := hist[len(hist)-1]
	return CollectResult{
		Value:     last.Value,
		ValueType: master.ValueType,
		Timestamp: now,
	}, nil
}

// resolveMaster идёт по цепочке master_item_id, детектируя циклы и ограничивая глубину.
func (c *DependentCollector) resolveMaster(ctx context.Context, startID uint64) (model.Item, error) {
	visited := map[uint64]bool{}
	cur := startID
	for depth := 0; depth < maxDependentDepth; depth++ {
		if visited[cur] {
			return model.Item{}, errors.New("dependent item cycle detected")
		}
		visited[cur] = true
		it, err := c.reader.GetItem(ctx, cur)
		if err != nil {
			return model.Item{}, err
		}
		if it.MasterItemID == nil {
			return it, nil
		}
		cur = *it.MasterItemID
	}
	return model.Item{}, errors.New("dependent item depth limit exceeded")
}
