-- Alerting foundation: media types, actions, alerts, deliveries, time periods,
-- maintenance, suppression and correlation.

CREATE TABLE media_types (
    mediatypeid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    type text NOT NULL,               -- webhook | smtp | script
    config jsonb NOT NULL DEFAULT '{}'::jsonb,
    status integer NOT NULL DEFAULT 0,
    created_by bigint REFERENCES users(userid) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE actions (
    actionid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    status integer NOT NULL DEFAULT 0,
    esc_period text NOT NULL DEFAULT '1h',
    created_by bigint REFERENCES users(userid) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE action_conditions (
    conditionid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actionid bigint NOT NULL REFERENCES actions(actionid) ON DELETE CASCADE,
    conditiontype integer NOT NULL DEFAULT 0,
    operator integer NOT NULL DEFAULT 0,
    value text NOT NULL DEFAULT ''
);

CREATE TABLE action_operations (
    operationid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actionid bigint NOT NULL REFERENCES actions(actionid) ON DELETE CASCADE,
    operationtype integer NOT NULL DEFAULT 0,
    mediatypeid bigint REFERENCES media_types(mediatypeid) ON DELETE SET NULL,
    userid bigint REFERENCES users(userid) ON DELETE SET NULL,
    subject text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT ''
);

CREATE TABLE user_media (
    usermediaid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    userid bigint NOT NULL REFERENCES users(userid) ON DELETE CASCADE,
    mediatypeid bigint NOT NULL REFERENCES media_types(mediatypeid) ON DELETE CASCADE,
    sendto text NOT NULL DEFAULT '',
    active integer NOT NULL DEFAULT 0,
    severity integer NOT NULL DEFAULT 0,
    period text NOT NULL DEFAULT '1-7,00:00-24:00'
);

CREATE TABLE alerts (
    alertid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    eventid bigint NOT NULL REFERENCES events(eventid) ON DELETE CASCADE,
    actionid bigint NOT NULL REFERENCES actions(actionid) ON DELETE CASCADE,
    mediatypeid bigint REFERENCES media_types(mediatypeid) ON DELETE SET NULL,
    userid bigint REFERENCES users(userid) ON DELETE SET NULL,
    status integer NOT NULL DEFAULT 0,      -- 0 pending, 1 sent, 2 failed, 3 recovered
    retries integer NOT NULL DEFAULT 0,
    next_attempt_at bigint NOT NULL DEFAULT 0,
    last_error text NOT NULL DEFAULT '',
    sent_at bigint NOT NULL DEFAULT 0,
    dedupe_key text NOT NULL DEFAULT '',
    idempotency_key text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE alert_deliveries (
    deliveryid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    alertid bigint NOT NULL REFERENCES alerts(alertid) ON DELETE CASCADE,
    attempt integer NOT NULL DEFAULT 0,
    status integer NOT NULL DEFAULT 0,
    error text NOT NULL DEFAULT '',
    sent_at bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE timeperiods (
    timeperiodid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    config jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE maintenance_windows (
    maintenanceid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    active_since bigint NOT NULL DEFAULT 0,
    active_till bigint NOT NULL DEFAULT 0,
    timeperiodid bigint REFERENCES timeperiods(timeperiodid) ON DELETE SET NULL,
    status integer NOT NULL DEFAULT 0,
    created_by bigint REFERENCES users(userid) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE event_suppressions (
    suppressionid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    conditions jsonb NOT NULL DEFAULT '{}'::jsonb,
    status integer NOT NULL DEFAULT 0,
    created_by bigint REFERENCES users(userid) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE event_correlations (
    correlationid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    conditions jsonb NOT NULL DEFAULT '{}'::jsonb,
    operations jsonb NOT NULL DEFAULT '{}'::jsonb,
    status integer NOT NULL DEFAULT 0,
    created_by bigint REFERENCES users(userid) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE escalations (
    escalationid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    status integer NOT NULL DEFAULT 0,
    created_by bigint REFERENCES users(userid) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE escalation_steps (
    stepid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    escalationid bigint NOT NULL REFERENCES escalations(escalationid) ON DELETE CASCADE,
    step integer NOT NULL DEFAULT 0,
    delay text NOT NULL DEFAULT '0',
    operationtype integer NOT NULL DEFAULT 0,
    mediatypeid bigint REFERENCES media_types(mediatypeid) ON DELETE SET NULL,
    userid bigint REFERENCES users(userid) ON DELETE SET NULL,
    subject text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT ''
);

CREATE TABLE notification_templates (
    templateid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL UNIQUE,
    mediatypeid bigint REFERENCES media_types(mediatypeid) ON DELETE SET NULL,
    subject text NOT NULL DEFAULT '',
    body text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE event_tags (
    eventtagid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    eventid bigint NOT NULL REFERENCES events(eventid) ON DELETE CASCADE,
    tag text NOT NULL,
    value text NOT NULL DEFAULT ''
);

CREATE INDEX idx_action_conditions_actionid ON action_conditions (actionid);
CREATE INDEX idx_action_operations_actionid ON action_operations (actionid);
CREATE INDEX idx_user_media_userid ON user_media (userid);
CREATE INDEX idx_alerts_eventid ON alerts (eventid);
CREATE INDEX idx_alerts_status_next ON alerts (status, next_attempt_at);
CREATE INDEX idx_alert_deliveries_alertid ON alert_deliveries (alertid);
CREATE INDEX idx_escalation_steps_escalationid ON escalation_steps (escalationid);
CREATE INDEX idx_event_tags_eventid ON event_tags (eventid);
