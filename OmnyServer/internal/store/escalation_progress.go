package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// Older deliveries may have confirmations but no active step yet.
func (p *Postgres) UnfinishedEscalationSteps(ctx context.Context, alertID uint64) ([]int, error) {
	var steps []int
	err := p.pool.QueryRow(ctx, `
 SELECT ARRAY(
   SELECT s.step FROM alerts a JOIN escalation_steps s ON s.stepid=a.active_step_id
   WHERE a.alertid=$1
   UNION ALL
   SELECT r.step FROM escalation_recipient_progress r
   WHERE r.alertid=$1 AND (SELECT active_step_id FROM alerts WHERE alertid=$1) IS NULL GROUP BY r.alertid, r.step
   HAVING max(r.previous_delivery)=(
     SELECT coalesce(max(d.deliveryid),0) FROM alert_deliveries d
     WHERE d.alertid=r.alertid AND d.escalation_step=r.step AND d.status=1
   )
 )`, alertID).Scan(&steps)
	return steps, err
}

// The last success identifies the cycle. Only FinishDelivery can advance it,
// in the same transaction that clears active_step_id.
func (p *Postgres) BeginEscalationCycle(ctx context.Context, d Delivery, step model.EscalationStep) (uint64, [][]byte, error) {
	var previous uint64
	var recipients [][]byte
	err := p.withDelivery(ctx, d, func(tx pgx.Tx) error {
		if err := oneDelivery(tx.Exec(ctx, `UPDATE alerts a SET active_step_id=s.stepid
 FROM escalation_steps s WHERE a.alertid=$1 AND s.stepid=$2 AND s.step=$3
 AND s.escalationid=a.escalation_id AND (a.active_step_id IS NULL OR a.active_step_id=s.stepid)`,
			d.AlertID, step.StepID, step.Step)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
 WITH cycle AS (
   SELECT coalesce(max(deliveryid),0) AS previous
   FROM alert_deliveries WHERE alertid=$1 AND escalation_step=$2 AND status=1
 )
 SELECT previous, ARRAY(
   SELECT recipient FROM escalation_recipient_progress
   WHERE alertid=$1 AND step=$2 AND previous_delivery=cycle.previous
 ) FROM cycle`, d.AlertID, step.Step).Scan(&previous, &recipients)
	})
	return previous, recipients, err
}
