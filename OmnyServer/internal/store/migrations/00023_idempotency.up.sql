-- Идемпотентность: уникальные индексы для безопасного параллельного запуска
-- (alerter FOR UPDATE SKIP LOCKED, trends ON CONFLICT, dedupe_key).

-- Дедупликация трендов (если агрегация уже запускалась без ON CONFLICT).
DELETE FROM trends a USING trends b
WHERE a.itemid = b.itemid AND a.clock = b.clock AND a.ctid > b.ctid;
DELETE FROM trends_uint a USING trends_uint b
WHERE a.itemid = b.itemid AND a.clock = b.clock AND a.ctid > b.ctid;

-- Уникальные индексы для идемпотентной агрегации трендов.
CREATE UNIQUE INDEX idx_trends_itemid_clock ON trends (itemid, clock);
CREATE UNIQUE INDEX idx_trends_uint_itemid_clock ON trends_uint (itemid, clock);

-- Уникальный dedupe_key для идемпотентного создания уведомлений.
CREATE UNIQUE INDEX idx_alerts_dedupe_key ON alerts (dedupe_key) WHERE dedupe_key != '';
