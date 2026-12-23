CREATE TABLE alert_event_jobs (
    eventid bigint PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    attempt bigint NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    planned boolean NOT NULL DEFAULT false,
    last_error varchar(64) NOT NULL DEFAULT '',
    outcome text CHECK (outcome IN ('closed','queued','maintenance','suppressed',
        'linked','correlated','no_actions','no_operations')),
    finished_at timestamptz,
    CHECK ((finished_at IS NULL) = (outcome IS NULL)),
    CHECK (finished_at IS NULL OR lease_until IS NULL)
);
CREATE INDEX alert_event_ready ON alert_event_jobs(available_at,eventid) WHERE finished_at IS NULL;
CREATE INDEX alert_event_finished ON alert_event_jobs(finished_at) WHERE finished_at IS NOT NULL;

CREATE TABLE alert_event_operations (
    eventid bigint NOT NULL REFERENCES alert_event_jobs ON DELETE CASCADE,
    dedupe_key text NOT NULL CHECK (dedupe_key <> ''),
    position integer NOT NULL,
    actionid bigint NOT NULL,
    mediatypeid bigint,
    userid bigint,
    escalation_id bigint,
    subject text NOT NULL,
    message text NOT NULL,
    idempotency_key text NOT NULL CHECK (idempotency_key <> ''),
    PRIMARY KEY (eventid,dedupe_key)
);
