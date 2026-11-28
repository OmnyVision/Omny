package housekeeper

import (
	"context"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/metrics"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/retention"
	"omny.dev/server/internal/store"
)

// Housekeeper удаляет устаревшие события, записи аудита, закрытые проблемы и
// применяет retention-политики к истории.
type Housekeeper struct {
	store    store.Store
	log      zerolog.Logger
	interval time.Duration
	metrics  *metrics.Registry

	eventsRetention  time.Duration
	auditRetention   time.Duration
	problemRetention time.Duration
	logRetention     time.Duration
}

// New создаёт housekeeper с периодами хранения по умолчанию.
func New(st store.Store, log zerolog.Logger) *Housekeeper {
	return &Housekeeper{
		store:            st,
		log:              log,
		interval:         time.Hour,
		eventsRetention:  90 * 24 * time.Hour,
		auditRetention:   365 * 24 * time.Hour,
		problemRetention: 30 * 24 * time.Hour,
		logRetention:     3 * 24 * time.Hour,
	}
}

// SetMetrics подключает реестр метрик (необязательно).
func (h *Housekeeper) SetMetrics(m *metrics.Registry) { h.metrics = m }

// SetLogRetention задаёт период хранения логов ВМ (в днях).
func (h *Housekeeper) SetLogRetention(days int) {
	if days > 0 {
		h.logRetention = time.Duration(days) * 24 * time.Hour
	}
}

// Run периодически выполняет очистку, пока не будет отменён ctx.
func (h *Housekeeper) Run(ctx context.Context) {
	h.cleanup(ctx)
	ticker := time.NewTicker(h.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.cleanup(ctx)
		}
	}
}

// advisoryLockKey — ключ advisory lock для housekeeper (идемпотентность).
const advisoryLockKey = 0x6f6d6e795f686b // "omny_hk"

func (h *Housekeeper) cleanup(ctx context.Context) {
	// Advisory lock: только один worker выполняет очистку одновременно.
	acquired, err := h.store.TryAdvisoryLock(ctx, advisoryLockKey)
	if err != nil {
		h.log.Error().Err(err).Msg("acquire advisory lock")
		return
	}
	if !acquired {
		return
	}
	defer func() { _ = h.store.UnlockAdvisoryLock(ctx, advisoryLockKey) }()

	now := time.Now().Unix()

	if err := h.store.CleanupEvents(ctx, now-int64(h.eventsRetention.Seconds())); err != nil {
		h.log.Error().Err(err).Msg("cleanup events")
	}
	if err := h.store.CleanupAuditLog(ctx, now-int64(h.auditRetention.Seconds())); err != nil {
		h.log.Error().Err(err).Msg("cleanup audit log")
	}
	if err := h.store.CleanupClosedProblems(ctx, now-int64(h.problemRetention.Seconds())); err != nil {
		h.log.Error().Err(err).Msg("cleanup closed problems")
	}
	if err := h.store.DeleteLogsOlderThan(ctx, now-int64(h.logRetention.Seconds())); err != nil {
		h.log.Error().Err(err).Msg("cleanup vm logs")
	}
	h.applyRetention(ctx)
}

// applyRetention применяет retention-политики. Единый источник истины приоритета —
// retention.Resolve (item > group > global). Global обрабатывает TimescaleDB,
// поэтому применяются только item/group scopes.
func (h *Housekeeper) applyRetention(ctx context.Context) {
	policies, err := h.store.ListRetentionPolicies(ctx)
	if err != nil {
		h.incRetentionError()
		h.log.Error().Err(err).Msg("list retention policies")
		return
	}
	policyMap := make(map[uint64]model.RetentionPolicy, len(policies))
	for _, p := range policies {
		policyMap[p.PolicyID] = p
	}

	bindings, err := h.store.ListRetentionBindings(ctx)
	if err != nil {
		h.incRetentionError()
		h.log.Error().Err(err).Msg("list retention bindings")
		return
	}

	itemGroups, err := h.store.ListItemGroupIDs(ctx)
	if err != nil {
		h.incRetentionError()
		h.log.Error().Err(err).Msg("list item groups")
		return
	}

	now := time.Now().Unix()
	// Группируем элементы по эффективной политике (источник истины — Resolve).
	type key struct {
		name                    string
		historyDays, trendsDays int
	}
	byPolicy := make(map[key][]uint64)
	for itemID, groupIDs := range itemGroups {
		pol, scope, ok := retention.Resolve(policyMap, bindings, itemID, groupIDs)
		if !ok || scope == retention.ScopeGlobal {
			continue
		}
		k := key{pol.Name, pol.HistoryDays, pol.TrendsDays}
		byPolicy[k] = append(byPolicy[k], itemID)
	}

	for k, itemIDs := range byPolicy {
		historyCutoff := now - int64(k.historyDays)*86400
		trendsCutoff := now - int64(k.trendsDays)*86400
		if err := h.store.DeleteHistoryOlderThan(ctx, itemIDs, historyCutoff, trendsCutoff); err != nil {
			h.incRetentionError()
			h.log.Error().Err(err).Msg("apply retention")
			continue
		}
		if h.metrics != nil {
			h.metrics.IncRetentionDeleted(int64(len(itemIDs)))
			h.metrics.IncRetentionDeletedForPolicy(k.name, int64(len(itemIDs)))
		}
	}
}

func (h *Housekeeper) incRetentionError() {
	if h.metrics != nil {
		h.metrics.IncRetentionErrors()
	}
}
