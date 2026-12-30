package plugin

import (
	"context"
	"errors"
	"strconv"
)

var ErrNoData = errors.New("diagnostic data unavailable")

type Counters struct {
	Errors   uint64 `json:"plugin_errors"`
	Timeouts uint64 `json:"plugin_timeouts"`
}

func (r *Registry) Counters() Counters {
	return Counters{r.errors.Load(), r.timeouts.Load()}
}

// Diagnostics reads local counters and published values only.
type Diagnostics struct {
	Counters func() Counters
	Read     func(string) (string, bool)
}

func (*Diagnostics) Keys() []string {
	return []string{"agent.queue.size", "agent.queue.util", "agent.queue.oldest", "agent.metrics.lost", "agent.logs.pending", "agent.delivery.latency", "agent.plugin.errors", "agent.plugin.timeouts"}
}
func (d *Diagnostics) Execute(ctx context.Context, key string, params []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(params) > 0 {
		return "", ErrUnsupported
	}
	switch key {
	case "agent.plugin.errors":
		return strconv.FormatUint(d.Counters().Errors, 10), nil
	case "agent.plugin.timeouts":
		return strconv.FormatUint(d.Counters().Timeouts, 10), nil
	}
	if d.Read != nil {
		if value, ok := d.Read(key); ok {
			return value, nil
		}
	}
	return "", ErrNoData
}
