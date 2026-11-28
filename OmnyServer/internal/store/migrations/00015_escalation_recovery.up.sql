-- Alerting: escalations, recovery operations, multiple operations.

-- alerts: привязка к схеме эскалации.
ALTER TABLE alerts ADD COLUMN escalation_id bigint REFERENCES escalations(escalationid) ON DELETE SET NULL;

-- alert_deliveries: номер шага эскалации (для идемпотентной доставки шагов).
ALTER TABLE alert_deliveries ADD COLUMN escalation_step integer;

-- action_operations: тип операции (notify|recovery), получатели и recovery-флаги.
ALTER TABLE action_operations ADD COLUMN op_type text NOT NULL DEFAULT 'notify';
ALTER TABLE action_operations ADD COLUMN send_to jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE action_operations ADD COLUMN close_problem boolean NOT NULL DEFAULT false;
ALTER TABLE action_operations ADD COLUMN ack_problem boolean NOT NULL DEFAULT false;
ALTER TABLE action_operations ADD COLUMN set_severity integer;

-- actions: необязательная схема эскалации.
ALTER TABLE actions ADD COLUMN escalation_id bigint REFERENCES escalations(escalationid) ON DELETE SET NULL;

-- escalations: интервал повтора последнего шага (сек).
ALTER TABLE escalations ADD COLUMN repeat_interval integer NOT NULL DEFAULT 1800;

-- escalation_steps: получатели, severity и задержка в секундах.
ALTER TABLE escalation_steps ADD COLUMN send_to jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE escalation_steps ADD COLUMN severity integer;
ALTER TABLE escalation_steps ADD COLUMN delay_seconds integer NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_alert_deliveries_escalation ON alert_deliveries (alertid, escalation_step);
