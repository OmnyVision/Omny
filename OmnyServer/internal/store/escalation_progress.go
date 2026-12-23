package store

import "context"

// A successful step delivery starts a new recipient set, including when
// the last step repeats within the same second.
func (p *Postgres) EscalationProgress(ctx context.Context, alertID uint64, step int) (uint64, [][]byte, error) {
	var previous uint64
	var recipients [][]byte
	err := p.pool.QueryRow(ctx, `
 WITH cycle AS (
   SELECT coalesce(max(deliveryid),0) AS previous
   FROM alert_deliveries WHERE alertid=$1 AND escalation_step=$2 AND status=1
 )
 SELECT previous, ARRAY(
   SELECT recipient FROM escalation_recipient_progress
   WHERE alertid=$1 AND step=$2 AND previous_delivery=cycle.previous
 ) FROM cycle`, alertID, step).Scan(&previous, &recipients)
	return previous, recipients, err
}

func (p *Postgres) ConfirmEscalationRecipient(ctx context.Context, alertID uint64, step int, previous uint64, recipient []byte) error {
	_, err := p.pool.Exec(ctx, `
 INSERT INTO escalation_recipient_progress(alertid,step,previous_delivery,recipient)
 VALUES ($1,$2,$3,$4)
 ON CONFLICT (alertid,step,recipient) DO UPDATE SET previous_delivery=EXCLUDED.previous_delivery
 WHERE escalation_recipient_progress.previous_delivery < EXCLUDED.previous_delivery`, alertID, step, previous, recipient)
	return err
}

func (p *Postgres) SetEscalationSeverity(ctx context.Context, eventID uint64, severity int) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE problem SET severity=$2 WHERE eventid=$1 AND r_eventid IS NULL`, eventID, severity)
	return tag.RowsAffected() == 1, err
}
