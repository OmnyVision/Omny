package alerter

import (
	"context"
	"slices"
	"time"

	"omny.dev/server/internal/model"
)

// Clock — инъекция времени для тестов.
type Clock func() time.Time

// escalationStore — минимальный контракт хранилища, нужный движку эскалаций.
type escalationStore interface {
	GetEscalation(ctx context.Context, id uint64) (model.Escalation, error)
	ListEscalationSteps(ctx context.Context, escalationID uint64) ([]model.EscalationStep, error)
	UnfinishedEscalationSteps(ctx context.Context, alertID uint64) ([]int, error)
	HasEscalationStepDelivered(ctx context.Context, alertID uint64, step int) (bool, error)
	LastEscalationStepDeliveredAt(ctx context.Context, alertID uint64, step int) (int64, error)
}

// EscalationEngine вычисляет, какой шаг эскалации должен сработать сейчас.
type EscalationEngine struct {
	store escalationStore
	now   Clock
}

func NewEscalationEngine(st escalationStore) *EscalationEngine {
	return &EscalationEngine{store: st, now: time.Now}
}

// SetClock подменяет источник времени (для тестов).
func (e *EscalationEngine) SetClock(c Clock) { e.now = c }

// Evaluate возвращает шаг эскалации, который должен быть доставлен сейчас, или nil.
// Каждый шаг доставляется ровно один раз; после всех шагов последний повторяется
// с интервалом RepeatInterval, пока проблема не закрыта.
func (e *EscalationEngine) Evaluate(ctx context.Context, alert model.Alert) (*model.EscalationStep, error) {
	if alert.EscalationID == nil {
		return nil, nil
	}
	esc, err := e.store.GetEscalation(ctx, *alert.EscalationID)
	if err != nil {
		return nil, err
	}
	steps, err := e.store.ListEscalationSteps(ctx, *alert.EscalationID)
	if err != nil {
		return nil, err
	}
	if len(steps) == 0 {
		return nil, nil
	}

	elapsed := e.now().Unix() - alert.CreatedAt.Unix()
	if elapsed < 0 {
		elapsed = 0
	}

	// Сначала завершаем начатый цикл, даже если за время аренды
	// наступил следующий шаг. Удалённые из схемы шаги не возобновляем.
	if len(steps) > 1 {
		unfinished, err := e.store.UnfinishedEscalationSteps(ctx, alert.AlertID)
		if err != nil {
			return nil, err
		}
		for i := range steps {
			if slices.Contains(unfinished, steps[i].Step) {
				return &steps[i], nil
			}
		}
	}

	// Последний шаг, у которого delay <= elapsed.
	var current *model.EscalationStep
	for i := range steps {
		if int64(steps[i].DelaySeconds) <= elapsed {
			current = &steps[i]
		}
	}
	if current == nil {
		return nil, nil
	}

	delivered, err := e.store.HasEscalationStepDelivered(ctx, alert.AlertID, current.Step)
	if err != nil {
		return nil, err
	}
	if !delivered {
		return current, nil
	}

	// Все шаги пройдены: повторяем последний шаг с интервалом RepeatInterval.
	last := steps[len(steps)-1]
	lastAt, err := e.store.LastEscalationStepDeliveredAt(ctx, alert.AlertID, last.Step)
	if err != nil {
		return nil, err
	}
	interval := int64(esc.RepeatInterval)
	if interval <= 0 {
		interval = 1800
	}
	if lastAt > 0 && e.now().Unix()-lastAt >= interval {
		return &last, nil
	}
	return nil, nil
}
