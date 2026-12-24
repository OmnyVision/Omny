package alerter

import (
	"context"
	"testing"
	"time"

	"omny.dev/server/internal/model"
)

type fakeEscStore struct {
	escalations map[uint64]model.Escalation
	steps       map[uint64][]model.EscalationStep
	delivered   map[uint64]map[int]int64 // alertid -> step -> sent_at
}

func (f *fakeEscStore) GetEscalation(_ context.Context, id uint64) (model.Escalation, error) {
	return f.escalations[id], nil
}
func (f *fakeEscStore) ListEscalationSteps(_ context.Context, id uint64) ([]model.EscalationStep, error) {
	return f.steps[id], nil
}
func (f *fakeEscStore) UnfinishedEscalationStepIDs(context.Context, uint64) ([]uint64, error) {
	return nil, nil
}
func (f *fakeEscStore) HasEscalationStepDelivered(_ context.Context, alertID uint64, step int) (bool, error) {
	if m, ok := f.delivered[alertID]; ok {
		_, ok := m[step]
		return ok, nil
	}
	return false, nil
}
func (f *fakeEscStore) LastEscalationStepDeliveredAt(_ context.Context, alertID uint64, step int) (int64, error) {
	if m, ok := f.delivered[alertID]; ok {
		return m[step], nil
	}
	return 0, nil
}

func newFakeEscStore() *fakeEscStore {
	return &fakeEscStore{
		escalations: map[uint64]model.Escalation{},
		steps:       map[uint64][]model.EscalationStep{},
		delivered:   map[uint64]map[int]int64{},
	}
}

func TestEvaluateEscalationSteps(t *testing.T) {
	f := newFakeEscStore()
	escID := uint64(1)
	f.escalations[escID] = model.Escalation{EscalationID: escID, RepeatInterval: 1800}
	f.steps[escID] = []model.EscalationStep{
		{StepID: 1, EscalationID: escID, Step: 1, DelaySeconds: 0},
		{StepID: 2, EscalationID: escID, Step: 2, DelaySeconds: 300},
		{StepID: 3, EscalationID: escID, Step: 3, DelaySeconds: 1800},
	}

	eng := NewEscalationEngine(f)
	base := time.Now()
	alert := model.Alert{AlertID: 100, EscalationID: &escID, CreatedAt: base}

	// t=0: шаг 1.
	eng.SetClock(func() time.Time { return base })
	s, err := eng.Evaluate(context.Background(), alert)
	if err != nil || s == nil || s.Step != 1 {
		t.Fatalf("t=0: step=%v err=%v", s, err)
	}

	// t=300: шаг 2 (после доставки шага 1).
	f.delivered[100] = map[int]int64{1: base.Unix()}
	eng.SetClock(func() time.Time { return base.Add(300 * time.Second) })
	s, err = eng.Evaluate(context.Background(), alert)
	if err != nil || s == nil || s.Step != 2 {
		t.Fatalf("t=300: step=%v err=%v", s, err)
	}

	// t=1800: шаг 3.
	f.delivered[100][2] = base.Add(300 * time.Second).Unix()
	eng.SetClock(func() time.Time { return base.Add(1800 * time.Second) })
	s, err = eng.Evaluate(context.Background(), alert)
	if err != nil || s == nil || s.Step != 3 {
		t.Fatalf("t=1800: step=%v err=%v", s, err)
	}

	// t=1801 (все шаги доставлены, до repeat_interval): nil.
	f.delivered[100][3] = base.Add(1800 * time.Second).Unix()
	eng.SetClock(func() time.Time { return base.Add(1801 * time.Second) })
	s, err = eng.Evaluate(context.Background(), alert)
	if err != nil || s != nil {
		t.Fatalf("t=1801: expected nil, got %v", s)
	}

	// t=3600 (после repeat_interval): повтор последнего шага.
	eng.SetClock(func() time.Time { return base.Add(3600 * time.Second) })
	s, err = eng.Evaluate(context.Background(), alert)
	if err != nil || s == nil || s.Step != 3 {
		t.Fatalf("t=3600: expected repeat of step 3, got %v", s)
	}
}

func TestEvaluateNoEscalation(t *testing.T) {
	f := newFakeEscStore()
	eng := NewEscalationEngine(f)
	s, err := eng.Evaluate(context.Background(), model.Alert{AlertID: 1})
	if err != nil || s != nil {
		t.Fatalf("expected nil for alert without escalation, got %v", s)
	}
}
