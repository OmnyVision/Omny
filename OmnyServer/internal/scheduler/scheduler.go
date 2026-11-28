package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/metrics"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/poller"
	"omny.dev/server/internal/preproc"
	"omny.dev/server/internal/worker"
)

// Scheduler управляет циклом пассивного опроса.
type Scheduler struct {
	cache    *cache.Config
	poller   *poller.Poller
	journal  *history.Journal
	log      zerolog.Logger
	interval time.Duration
	workers  int
	metrics  *metrics.Registry
	manager  *worker.Manager
}

func New(c *cache.Config, p *poller.Poller, journal *history.Journal, log zerolog.Logger, interval time.Duration, workers int) *Scheduler {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if workers <= 0 {
		workers = 4
	}
	return &Scheduler{cache: c, poller: p, journal: journal, log: log, interval: interval, workers: workers}
}

// SetMetrics подключает реестр метрик (необязательно).
func (s *Scheduler) SetMetrics(m *metrics.Registry) { s.metrics = m }

// SetManager подключает менеджер лизинга/шардирования (nil — опрашивать всё).
func (s *Scheduler) SetManager(m *worker.Manager) { s.manager = m }

// Run выполняет опрос, пока не будет отменён ctx.
func (s *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pollOnce(ctx, s.pollItem)
		}
	}
}

func (s *Scheduler) pollOnce(ctx context.Context, poll func(context.Context, model.Item) bool) {
	if s.manager != nil {
		pass, cancel, ok := s.manager.Pass(ctx)
		if !ok {
			s.log.Warn().Msg("worker lease lost; skipping poll")
			return
		}
		defer cancel()
		ctx = pass
	}
	started := time.Now()
	var mu sync.Mutex
	hosts := make(map[uint64]struct{})
	reads := 0
	var snapshot *worker.Snapshot
	items := s.cache.Items()

	jobs := make(chan model.Item)
	var wg sync.WaitGroup
	for i := 0; i < s.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if ctx.Err() != nil {
					return
				}
				if poll(ctx, it) {
					mu.Lock()
					hosts[it.HostID] = struct{}{}
					mu.Unlock()
				}
			}
		}()
	}

dispatch:
	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		host, exists := s.cache.Host(it.HostID)
		if !exists || host.Status != 0 || it.Collector(host) != 0 {
			continue
		}
		if !isPollable(it.Type) || it.Status != 0 {
			continue
		}
		// Шардирование: опрашиваем только хосты, принадлежащие этому worker'у.
		if s.manager != nil {
			if snapshot == nil {
				var err error
				reads++
				snapshot, err = s.manager.Snapshot(ctx)
				if err != nil {
					s.log.Warn().Err(err).Msg("read worker lease snapshot")
					break dispatch
				}
			}
			if !snapshot.OwnsHost(it.HostID) {
				continue
			}
		}
		select {
		case jobs <- it:
		case <-ctx.Done():
			break dispatch
		}
	}
	dispatchDuration := time.Since(started)
	close(jobs)
	wg.Wait()
	s.log.Debug().Int("lease_list_reads", reads).Int("polled_hosts", len(hosts)).Dur("dispatch_duration", dispatchDuration).Msg("poll pass")
}

func isPollable(t int) bool {
	switch t {
	case model.ItemTypeAgent,
		model.ItemTypeSimple,
		model.ItemTypeInternal,
		model.ItemTypeSNMP,
		model.ItemTypeHTTP,
		model.ItemTypeCalculated,
		model.ItemTypeAggregate,
		model.ItemTypeDependent:
		return true
	default:
		return false
	}
}

func (s *Scheduler) pollItem(ctx context.Context, it model.Item) bool {
	host, ok := s.cache.Host(it.HostID)
	if !ok {
		return false
	}
	v, err := s.poller.Poll(ctx, host, it)
	if err != nil {
		if errors.Is(err, preproc.ErrDrop) {
			// Значение подавлено throttling — не ошибка, просто пропускаем.
			return false
		}
		if s.metrics != nil {
			s.metrics.IncPollsFailed()
		}
		s.log.Debug().Err(err).Uint64("itemid", it.ItemID).Str("key", it.Key).Msg("poll failed")
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if err := s.journal.Append(v); err != nil {
		s.log.Error().Err(err).Uint64("itemid", it.ItemID).Msg("persist poll result")
		if s.metrics != nil {
			s.metrics.IncPollsFailed()
		}
		return false
	}
	return true
}
