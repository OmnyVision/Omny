package poller

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// AggregateCollector реализует тип элемента 16 (aggregate).
// Параметры: function (min|max|avg|sum|count|last) и key (точный или prefix*).
type AggregateCollector struct {
	reader HistoryReader
}

func NewAggregateCollector(reader HistoryReader) *AggregateCollector {
	return &AggregateCollector{reader: reader}
}

func (c *AggregateCollector) Type() int { return model.ItemTypeAggregate }

func (c *AggregateCollector) Collect(ctx context.Context, item model.Item, _ model.Host) (CollectResult, error) {
	fn, _ := item.Params["function"].(string)
	if fn == "" {
		fn = "last"
	}
	key, _ := item.Params["key"].(string)
	if key == "" {
		return CollectResult{ErrorClass: "config"}, errors.New("aggregate item requires params.key")
	}

	items, err := c.reader.ListItems(ctx)
	if err != nil {
		return CollectResult{ErrorClass: "eval"}, err
	}

	prefix := strings.HasSuffix(key, "*")
	base := strings.TrimSuffix(key, "*")
	var matched []uint64
	for _, it := range items {
		if prefix && strings.HasPrefix(it.Key, base) || !prefix && it.Key == base {
			matched = append(matched, it.ItemID)
		}
	}
	if len(matched) == 0 {
		return CollectResult{ErrorClass: "eval"}, errors.New("no items matched aggregate key")
	}

	now := time.Now().Unix()
	var vals []float64
	for _, id := range matched {
		hist, err := c.reader.QueryHistory(ctx, []uint64{id}, now-3600, now)
		if err != nil || len(hist) == 0 {
			continue
		}
		f, err := strconv.ParseFloat(hist[len(hist)-1].Value, 64)
		if err != nil {
			continue
		}
		vals = append(vals, f)
	}

	val, err := aggregate(fn, vals)
	if err != nil {
		return CollectResult{ErrorClass: "eval"}, err
	}
	return CollectResult{
		Value:     strconv.FormatFloat(val, 'f', -1, 64),
		ValueType: model.ValueTypeFloat,
		Timestamp: now,
	}, nil
}

func aggregate(fn string, vals []float64) (float64, error) {
	switch fn {
	case "count":
		return float64(len(vals)), nil
	case "last":
		if len(vals) == 0 {
			return 0, errors.New("no data")
		}
		return vals[len(vals)-1], nil
	}

	if len(vals) == 0 {
		return 0, errors.New("no data")
	}
	sum := vals[0]
	min := vals[0]
	max := vals[0]
	for _, v := range vals[1:] {
		sum += v
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	switch fn {
	case "min":
		return min, nil
	case "max":
		return max, nil
	case "avg":
		return sum / float64(len(vals)), nil
	case "sum":
		return sum, nil
	default:
		return 0, errors.New("unsupported aggregate function " + fn)
	}
}
