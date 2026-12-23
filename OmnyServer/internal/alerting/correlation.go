package alerting

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// CorrelationInput — контекст события для корреляции.
type CorrelationInput struct {
	EventID   uint64
	TriggerID uint64
	HostID    uint64
	Tags      map[string]string // tag -> value
}

// correlationStore — минимальный контракт хранилища для движка корреляции.
type correlationStore interface {
	ListEventCorrelations(ctx context.Context) ([]model.EventCorrelation, error)
	FindCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string) (uint64, error)
	RecordCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string, rootEventID uint64) error
	RecordCorrelationLink(ctx context.Context, correlationID, rootEventID, childEventID uint64) error
}

// CorrelationEngine связывает вторичные события с root-проблемой.
type CorrelationEngine struct {
	store correlationStore
}

func NewCorrelationEngine(st correlationStore) *CorrelationEngine {
	return &CorrelationEngine{store: st}
}

// Correlate определяет, является ли событие root или вторичным, и связывает его.
func (e *CorrelationEngine) Correlate(ctx context.Context, in CorrelationInput) (model.CorrelationResult, error) {
	rules, err := e.store.ListEventCorrelations(ctx)
	if err != nil {
		return model.CorrelationResult{}, err
	}

	for _, rule := range rules {
		if rule.Status != 0 {
			continue
		}
		rule.SetDefaults()
		key := groupKey(rule, in)
		if key == "" && (rule.GroupBy == "host" || rule.GroupBy == "trigger" || rule.GroupBy == "tag") {
			continue
		}
		if err := rule.Validate(); err != nil {
			return model.CorrelationResult{}, &planningError{fmt.Sprintf("invalid_correlation:%d", rule.CorrelationID), err}
		}
		root, err := e.store.FindCorrelationRoot(ctx, rule.CorrelationID, key)
		if err == nil {
			if root == in.EventID {
				return model.CorrelationResult{IsRoot: true}, nil
			}
			// Есть активный root — событие вторичное.
			if rule.Action == "link" {
				if err := e.store.RecordCorrelationLink(ctx, rule.CorrelationID, root, in.EventID); err != nil {
					return model.CorrelationResult{}, err
				}
				return model.CorrelationResult{IsRoot: false, RootEventID: &root, Linked: true}, nil
			}
			return model.CorrelationResult{IsRoot: false, RootEventID: &root, Suppressed: true}, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return model.CorrelationResult{}, err
		}
		// Root не найден — событие становится root.
		if err := e.store.RecordCorrelationRoot(ctx, rule.CorrelationID, key, in.EventID); err != nil {
			return model.CorrelationResult{}, err
		}
		return model.CorrelationResult{IsRoot: true}, nil
	}
	return model.CorrelationResult{IsRoot: true}, nil
}

// groupKey вычисляет ключ группировки события по правилу.
func groupKey(rule model.EventCorrelation, in CorrelationInput) string {
	switch rule.GroupBy {
	case "host":
		if in.HostID == 0 {
			return ""
		}
		return strconv.FormatUint(in.HostID, 10)
	case "trigger":
		if in.TriggerID == 0 {
			return ""
		}
		return strconv.FormatUint(in.TriggerID, 10)
	default: // tag
		if rule.GroupKey == "" {
			return ""
		}
		return in.Tags[rule.GroupKey]
	}
}
