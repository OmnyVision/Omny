ALTER TABLE alert_event_jobs DROP CONSTRAINT alert_event_jobs_outcome_check,
    ADD CONSTRAINT alert_event_jobs_outcome_check CHECK (outcome IN (
        'closed', 'trigger_removed', 'queued', 'maintenance', 'suppressed',
        'linked', 'correlated', 'no_actions', 'no_operations'
    )) NOT VALID;
ALTER TABLE alert_event_jobs VALIDATE CONSTRAINT alert_event_jobs_outcome_check;

CREATE TABLE escalation_recipient_progress (
    alertid bigint NOT NULL REFERENCES alerts(alertid) ON DELETE CASCADE,
    step integer NOT NULL,
    recipient bytea NOT NULL,
    previous_delivery bigint NOT NULL,
    PRIMARY KEY (alertid, step, recipient)
);
