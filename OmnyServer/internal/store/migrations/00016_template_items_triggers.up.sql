-- Template items and triggers: привязка триггеров к шаблонам.

ALTER TABLE triggers ADD COLUMN templateid bigint REFERENCES templates(templateid) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS idx_triggers_templateid ON triggers (templateid);
