package alerting

import (
	"context"
	"fmt"
	"strconv"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

// PlanRecovery uses the recovery snapshot even if the trigger has been
// edited or deleted. Only the first successful plan reads current actions.
func PlanRecovery(ctx context.Context, q store.AlertQueries, pr model.Problem) (store.AlertPlan, error) {
	if pr.REventID == nil || *pr.REventID == 0 {
		return fail("invalid_recovery", store.ErrConflict)
	}
	ev := eventContext(pr)
	hostLoaded := false
	vars := map[string]string{notification.MacroTriggerName: ev.Name, notification.MacroEventID: strconv.FormatUint(ev.EventID, 10)}
	actions, err := q.ListActions(ctx)
	if err != nil {
		return fail("actions", err)
	}
	plan := store.AlertPlan{Outcome: "no_actions"}
	for _, act := range actions {
		if act.Status != 0 {
			continue
		}
		ops, err := q.RecoveryOperations(ctx, act.ActionID)
		if err != nil {
			return fail("operations", err)
		}
		if len(ops) == 0 {
			continue
		}
		conds, err := q.ListActionConditions(ctx, act.ActionID)
		if err != nil {
			return fail("conditions", err)
		}
		if !hostLoaded && needsHost(conds, ev) {
			if err := ev.loadHost(ctx, q, pr.EventID); err != nil {
				return fail("host", err)
			}
			hostLoaded = true
		}
		matched, err := evaluateConditions(conds, ev)
		if err != nil {
			return fail(fmt.Sprintf("invalid_condition:%d", act.ActionID), err)
		}
		if !matched {
			continue
		}
		plan.Outcome = "no_operations"
		for _, op := range ops {
			// close_problem is already satisfied. Actions and operations arrive in ID order.
			plan.Ack = plan.Ack || op.AckProblem
			if op.SetSeverity != nil {
				if *op.SetSeverity < 0 || *op.SetSeverity > 5 {
					return fail("invalid_severity", model.ErrInvalidRule)
				}
				plan.Severity = op.SetSeverity
			}
			if op.MediaTypeID == nil {
				continue
			}
			plan.Alerts = append(plan.Alerts, model.Alert{EventID: ev.EventID, ActionID: act.ActionID, MediaTypeID: op.MediaTypeID, UserID: op.UserID, RecipientRequired: op.RecipientRequired,
				DedupeKey: fmt.Sprintf("recovery:v2:%d:%d:%d", ev.EventID, act.ActionID, op.OperationID), IdempotencyKey: newID(),
				Subject: "[RECOVERED] " + notification.ExpandMacros(op.Subject, vars), Message: notification.ExpandMacros(op.Message, vars)})
		}
	}
	return plan, nil
}

// A definite mismatch on another field excludes the action regardless
// of host availability or the order of its conditions.
func needsHost(conds []model.ActionCondition, ev EventContext) bool {
	needed := false
	for _, c := range conds {
		if c.ConditionType == CondHost {
			needed = true
			continue
		}
		if match, err := matchCondition(c, ev); err == nil && !match {
			return false
		}
	}
	return needed
}
