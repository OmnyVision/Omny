-- Включение расширения TimescaleDB в базе Omny.
-- Выполняется автоматически при первом старте контейнера postgres.
CREATE EXTENSION IF NOT EXISTS timescaledb;
