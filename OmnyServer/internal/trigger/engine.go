package trigger

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// BroadcastFunc отправляет realtime-событие в канал.
type BroadcastFunc func(channel string, payload any)

// Engine вычисляет триггеры и управляет жизненным циклом проблем.
type Engine struct {
	store     store.Store
	cache     *cache.Config
	log       zerolog.Logger
	window    time.Duration
	broadcast BroadcastFunc
}

func NewEngine(st store.Store, c *cache.Config, log zerolog.Logger) *Engine {
	return &Engine{store: st, cache: c, log: log, window: time.Hour}
}

// SetBroadcast подключает колбэк realtime-вещания (необязательный).
func (e *Engine) SetBroadcast(fn BroadcastFunc) { e.broadcast = fn }

// Вычисление триггеров элемента после фиксации истории.
func (e *Engine) ProcessItem(ctx context.Context, itemID uint64) error {
	triggers, err := e.store.ListTriggersByItem(ctx, itemID)
	if err != nil {
		e.log.Error().Err(err).Uint64("itemid", itemID).Msg("list triggers")
		return err
	}
	var failures error
	for _, tr := range triggers {
		if tr.Status != 0 {
			continue
		}
		failures = errors.Join(failures, e.evaluate(ctx, tr))
	}
	return failures
}

func (e *Engine) evaluate(ctx context.Context, tr model.Trigger) error {
	node, err := Parse(tr.Expression)
	if err != nil {
		e.log.Error().Err(err).Uint64("triggerid", tr.TriggerID).Msg("parse trigger")
		return nil
	}

	for attempt := 0; attempt < 3; attempt++ {
		state, err := e.store.GetTriggerState(ctx, tr.TriggerID)
		if errors.Is(err, store.ErrNotFound) {
			return nil // Trigger removed since ListTriggersByItem.
		}
		if err != nil {
			return err
		}
		provider := &provider{ctx: ctx, cache: e.cache, store: e.store, window: e.window}
		result, err := node.Eval(provider)
		if err != nil {
			e.log.Debug().Err(err).Uint64("triggerid", tr.TriggerID).Msg("eval trigger")
			return provider.readErr
		}
		fired, open := result != 0, state.OpeningID != 0
		if fired == open {
			current, err := e.store.GetTriggerState(ctx, tr.TriggerID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil || current == state {
				return err
			}
			continue
		}
		changed, err := e.transition(ctx, tr, state)
		if err != nil {
			return err
		}
		if !changed {
			if open {
				return nil // Never redirect a stale close to the next opening.
			}
			continue // A competing cycle invalidated the observed closed state.
		}
		if !provider.readHistory {
			return nil
		}
		// Confirm the transition against any newer samples before acknowledging.
	}
	// Leave the ingest job available for another worker after lease expiry.
	return store.ErrConflict
}

func (e *Engine) transition(ctx context.Context, tr model.Trigger, state store.TriggerState) (bool, error) {
	opening := state.OpeningID
	now := time.Now().Unix()
	if opening == 0 {
		pr, err := e.store.CreateProblem(ctx, model.Problem{
			ObjectID: tr.TriggerID,
			Clock:    now,
			Severity: tr.Priority,
			Name:     tr.Description,
		}, state.Version)
		if err != nil {
			e.log.Error().Err(err).Msg("create problem")
			return false, err
		}
		if pr.EventID == 0 {
			return false, nil
		}
		e.log.Info().Uint64("eventid", pr.EventID).Str("name", tr.Description).Msg("problem created")
		if e.broadcast != nil {
			e.broadcast("problems", pr)
			e.broadcast("events", map[string]any{"eventid": pr.EventID, "value": 1, "name": tr.Description, "severity": tr.Priority})
		}
		return true, nil
	}
	recoveryID, err := e.store.RecoverProblem(ctx, tr.TriggerID, opening, now)
	if err != nil {
		e.log.Error().Uint64("opening", opening).Msg("close problem")
		return false, err
	}
	if recoveryID == 0 {
		return false, nil
	}
	e.log.Info().Uint64("triggerid", tr.TriggerID).Msg("problem recovered")
	if e.broadcast != nil {
		e.broadcast("problems", map[string]any{"objectid": tr.TriggerID, "recovered": true})
		e.broadcast("events", map[string]any{"objectid": tr.TriggerID, "value": 0, "name": tr.Description})
	}
	return true, nil
}

// provider реализует DataProvider поверх store и cache.
type provider struct {
	readErr     error
	readHistory bool
	ctx         context.Context
	cache       *cache.Config
	store       store.Store
	window      time.Duration
}

// Function находит элемент данных и применяет триггерную функцию к его истории.
func (p *provider) Function(host, itemKey, function string, params []string) (float64, error) {
	item, ok := p.cache.ItemByKey(host, itemKey)
	if !ok {
		return 0, fmt.Errorf("item not found: %s:%s", host, itemKey)
	}

	till := time.Now().Unix()
	from := till - int64(p.window.Seconds())
	p.readHistory = true
	values, err := p.store.QueryHistory(p.ctx, []uint64{item.ItemID}, from, till)
	if err != nil {
		p.readErr = err
		return 0, err
	}

	var pts []HistoryPoint
	for _, v := range values {
		f, err := strconv.ParseFloat(v.Value, 64)
		if err != nil {
			continue
		}
		pts = append(pts, HistoryPoint{Clock: v.Clock, Value: f})
	}
	return ApplyFunction(function, params, pts)
}
