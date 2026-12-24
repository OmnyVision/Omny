package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func (p *Postgres) ConfirmEscalationRecipient(ctx context.Context, d Delivery, step int, previous uint64, recipient []byte) error {
	return p.withDelivery(ctx, d, func(tx pgx.Tx) error {
		return oneDelivery(tx.Exec(ctx, `
 INSERT INTO escalation_recipient_progress(alertid,step,previous_delivery,recipient)
 SELECT $1,$2,$3,$4 WHERE $3::bigint=(SELECT coalesce(max(deliveryid),0) FROM alert_deliveries
 WHERE alertid=$1 AND escalation_step=$2 AND status=1)
 ON CONFLICT (alertid,step,recipient) DO UPDATE SET previous_delivery=EXCLUDED.previous_delivery
 WHERE escalation_recipient_progress.previous_delivery<EXCLUDED.previous_delivery`, d.AlertID, step, previous, recipient))
	})
}
func (p *Postgres) SetEscalationSeverity(ctx context.Context, d Delivery, severity int) error {
	return p.withDelivery(ctx, d, func(tx pgx.Tx) error {
		return oneDelivery(tx.Exec(ctx, "UPDATE problem SET severity=$2 WHERE eventid=$1 AND r_eventid IS NULL", d.EventID, severity))
	})
}
