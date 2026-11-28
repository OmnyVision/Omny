package trends

import (
	"context"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/store"
)

// Aggregator периодически агрегирует историю в часовые тренды.
type Aggregator struct {
	store    store.Store
	log      zerolog.Logger
	interval time.Duration
}

func NewAggregator(st store.Store, log zerolog.Logger) *Aggregator {
	return &Aggregator{store: st, log: log, interval: time.Second}
}

// Run обрабатывает очередь закрытых интервалов до отмены ctx.
func (a *Aggregator) Run(ctx context.Context) {
	a.tick(ctx)
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.tick(ctx)
		}
	}
}

func (a *Aggregator) tick(ctx context.Context) {
	now := time.Now().Unix()
	enabled, err := a.store.DownsamplingEnabled(ctx)
	if err != nil {
		a.log.Error().Err(err).Msg("read downsampling setting")
		return
	}
	if err := a.store.PlanTrendHours(ctx, now, enabled); err != nil {
		a.log.Error().Err(err).Msg("plan trend hours")
		return
	}
	for range 64 {
		started := time.Now()
		done, err := a.store.ProcessTrendJob(ctx, now, enabled)
		if err != nil {
			a.log.Error().Err(err).Msg("rebuild trend interval")
			return
		}
		if !done {
			return
		}
		a.log.Debug().Dur("transaction_duration", time.Since(started)).Msg("processed trend interval")
	}
}
