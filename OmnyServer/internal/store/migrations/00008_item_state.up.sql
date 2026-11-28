-- Таблица последнего успешного значения по каждому элементу данных.
-- Используется для расчёта freshness/availability (last_received_at).
CREATE TABLE item_state (
    itemid bigint PRIMARY KEY REFERENCES items(itemid) ON DELETE CASCADE,
    last_clock bigint NOT NULL DEFAULT 0
);

CREATE INDEX idx_item_state_clock ON item_state (last_clock);
