-- Event correlation + расширенный suppression + time periods.

-- Правила корреляции: явные колонки группировки и действия.
ALTER TABLE event_correlations ADD COLUMN group_by text NOT NULL DEFAULT 'tag';
ALTER TABLE event_correlations ADD COLUMN group_key text NOT NULL DEFAULT '';
ALTER TABLE event_correlations ADD COLUMN action text NOT NULL DEFAULT 'link';

-- Состояние корреляции: активный root-событие по ключу группировки.
CREATE TABLE correlation_state (
    correlationid bigint NOT NULL REFERENCES event_correlations(correlationid) ON DELETE CASCADE,
    group_key text NOT NULL,
    root_eventid bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (correlationid, group_key)
);

-- Связи root -> child (для аудита и отображения).
CREATE TABLE event_correlation_links (
    linkid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    correlationid bigint NOT NULL REFERENCES event_correlations(correlationid) ON DELETE CASCADE,
    root_eventid bigint NOT NULL,
    child_eventid bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_corr_links_root ON event_correlation_links (root_eventid);
CREATE INDEX idx_corr_links_child ON event_correlation_links (child_eventid);

-- Расширенные условия suppression (item/host/trigger/tag) + срок действия.
ALTER TABLE event_suppressions ADD COLUMN item_id bigint;
ALTER TABLE event_suppressions ADD COLUMN host_id bigint;
ALTER TABLE event_suppressions ADD COLUMN trigger_id bigint;
ALTER TABLE event_suppressions ADD COLUMN tag_key text;
ALTER TABLE event_suppressions ADD COLUMN tag_value text;
ALTER TABLE event_suppressions ADD COLUMN active_until bigint NOT NULL DEFAULT 0;
