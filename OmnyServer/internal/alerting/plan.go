package alerting

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

type planningError struct {
	stage string
	cause error
}

func (e *planningError) Error() string { return e.stage }

func (e *planningError) Unwrap() error { return e.cause }

func fail(stage string, err error) (store.AlertPlan, error) {
	return store.AlertPlan{}, &planningError{stage, err}
}

func finish(reason string) (store.AlertPlan, error) {
	return store.AlertPlan{Outcome: reason}, nil
}

func PlanOpening(ctx context.Context, q store.AlertQueries, pr model.Problem) (store.AlertPlan, error) {
	ev := EventContext{EventID: pr.EventID, Severity: pr.Severity, Name: pr.Name, TriggerID: pr.ObjectID}
	var err error
	ev.HostID, err = q.GetHostIDByTrigger(ctx, pr.ObjectID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fail("host", err)
	}
	ev.Tags, err = q.GetTriggerTags(ctx, pr.ObjectID)
	if errors.Is(err, store.ErrNotFound) {
		return finish("trigger_removed")
	}
	if err != nil {
		return fail("tags", err)
	}
	res, err := NewCorrelationEngine(q).Correlate(ctx, CorrelationInput{EventID: pr.EventID, TriggerID: pr.ObjectID, HostID: ev.HostID, Tags: ev.Tags})
	if err != nil {
		var invalid *planningError
		if errors.As(err, &invalid) {
			return store.AlertPlan{}, err
		}
		return fail("correlation", err)
	}
	if res.Linked {
		return finish("linked")
	}
	if !res.IsRoot {
		return finish("correlated")
	}

	return planNotifications(ctx, q, pr, ev)
}

func planNotifications(ctx context.Context, q store.AlertQueries, pr model.Problem, ev EventContext) (store.AlertPlan, error) {
	windows, err := q.ListActiveMaintenanceWindows(ctx, pr.Clock)
	if err != nil {
		return fail("maintenance", err)
	}
	for _, w := range windows {
		if w.TimePeriodID == nil {
			return finish("maintenance")
		}
		tp, err := q.GetTimePeriod(ctx, *w.TimePeriodID)
		if err != nil {
			return fail("timeperiod", err)
		}
		entries, err := checkedPeriods(tp.Config)
		if err != nil {
			return fail("invalid_period", err)
		}
		if TimePeriodIsActive(entries, time.Unix(pr.Clock, 0)) {
			return finish("maintenance")
		}
	}
	rules, err := q.OpeningSuppressions(ctx, pr.Clock)
	if err != nil {
		return fail("suppression", err)
	}
	for _, s := range rules {
		if !matchSuppression(s, ev, pr.Clock) {
			continue
		}
		if err := s.Validate(); err != nil {
			return fail(fmt.Sprintf("invalid_suppression:%d", s.SuppressionID), err)
		}
		return finish("suppressed")
	}
	return planActions(ctx, q, pr, ev)
}

func planActions(ctx context.Context, q store.AlertQueries, pr model.Problem, ev EventContext) (store.AlertPlan, error) {
	actions, err := q.ListActions(ctx)
	if err != nil {
		return fail("actions", err)
	}
	vars := map[string]string{notification.MacroTriggerName: pr.Name, notification.MacroEventID: strconv.FormatUint(pr.EventID, 10)}
	var plan store.AlertPlan
	empty := "no_actions"
	for _, act := range actions {
		if act.Status != 0 {
			continue
		}
		conds, err := q.ListActionConditions(ctx, act.ActionID)
		if err != nil {
			return fail("conditions", err)
		}
		for _, c := range conds {
			if c.ConditionType == CondSeverity {
				if _, err := strconv.Atoi(strings.TrimSpace(c.Value)); err != nil || c.Operator == OpContains || c.Operator < 0 || c.Operator > OpLTE {
					return fail("invalid_condition", store.ErrConflict)
				}
			} else if (c.ConditionType != CondName && c.ConditionType != CondHost) || c.Operator < 0 || c.Operator > OpContains {
				return fail("invalid_condition", store.ErrConflict)
			}
		}
		if !MatchConditions(conds, ev) {
			continue
		}
		empty = "no_operations"
		ops, err := q.ListActionOperations(ctx, act.ActionID)
		if err != nil {
			return fail("operations", err)
		}
		add := func(key, subject, message string, media, user, esc *uint64) {
			plan.Alerts = append(plan.Alerts, model.Alert{
				EventID:        pr.EventID,
				ActionID:       act.ActionID,
				MediaTypeID:    media,
				UserID:         user,
				EscalationID:   esc,
				DedupeKey:      fmt.Sprintf("%d:%d:%s", pr.EventID, act.ActionID, key),
				IdempotencyKey: newID(),
				Subject:        notification.ExpandMacros(subject, vars),
				Message:        notification.ExpandMacros(message, vars),
			})
		}
		for _, op := range ops {
			switch op.OpType {
			case "", "notify":
				add(strconv.FormatUint(op.OperationID, 10), op.Subject, op.Message, op.MediaTypeID, op.UserID, nil)
			case "recovery":
				continue
			default:
				return fail("invalid_operation", store.ErrConflict)
			}
		}
		if act.EscalationID != nil {
			add(fmt.Sprintf("esc:%d", *act.EscalationID), pr.Name, pr.Name, nil, nil, act.EscalationID)
		}
	}
	if len(plan.Alerts) == 0 {
		return finish(empty)
	}
	return plan, nil
}

func checkedPeriods(config map[string]any) ([]model.TimePeriodEntry, error) {
	raw, ok := config["periods"].([]any)
	entries := ParseTimePeriodEntries(config)
	if !ok || len(raw) != len(entries) {
		return nil, store.ErrConflict
	}
	for i, e := range entries {
		if day, exists := raw[i].(map[string]any)["day_of_week"]; exists && (day != float64(e.DayOfWeek) || e.DayOfWeek < -1 || e.DayOfWeek > 6) {
			return nil, store.ErrConflict
		}
		for _, clock := range []string{e.StartTime, e.EndTime} {
			if _, err := parseClock(clock); err != nil {
				return nil, err
			}
		}
	}
	return entries, nil
}
