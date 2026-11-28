-- Персистентное состояние stateful-шагов предобработки (delta, delta_per_second, throttling).
-- Переживает рестарт сервера и реплики: состояние хранится в PostgreSQL, а не в памяти.
CREATE TABLE preprocessing_state (
    item_id bigint NOT NULL REFERENCES items(itemid) ON DELETE CASCADE,
    state_key text NOT NULL,       -- "delta" | "delta_per_second" | "throttling"
    last_value text,
    last_timestamp bigint,
    version integer NOT NULL DEFAULT 0,
    PRIMARY KEY (item_id, state_key)
);
