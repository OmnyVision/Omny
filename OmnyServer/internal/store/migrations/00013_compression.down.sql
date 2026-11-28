DROP INDEX IF EXISTS idx_auditlog_clock;
DROP INDEX IF EXISTS idx_events_clock;
DROP INDEX IF EXISTS idx_problem_open;

SELECT remove_compression_policy('trends_uint', if_exists => TRUE);
SELECT remove_compression_policy('trends', if_exists => TRUE);
SELECT remove_compression_policy('history_log', if_exists => TRUE);
SELECT remove_compression_policy('history_text', if_exists => TRUE);
SELECT remove_compression_policy('history_str', if_exists => TRUE);
SELECT remove_compression_policy('history_uint', if_exists => TRUE);
SELECT remove_compression_policy('history', if_exists => TRUE);
