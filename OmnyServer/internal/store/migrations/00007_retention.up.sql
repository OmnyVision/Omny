-- Retention policies for time-series data.
-- The time dimension is integer (epoch seconds), so use drop_created_before
-- (interval) which works for integer time dimensions.
SELECT add_retention_policy('history', drop_created_before => INTERVAL '90 days', if_not_exists => TRUE);
SELECT add_retention_policy('history_uint', drop_created_before => INTERVAL '90 days', if_not_exists => TRUE);
SELECT add_retention_policy('history_str', drop_created_before => INTERVAL '90 days', if_not_exists => TRUE);
SELECT add_retention_policy('history_text', drop_created_before => INTERVAL '90 days', if_not_exists => TRUE);
SELECT add_retention_policy('history_log', drop_created_before => INTERVAL '90 days', if_not_exists => TRUE);
SELECT add_retention_policy('trends', drop_created_before => INTERVAL '365 days', if_not_exists => TRUE);
SELECT add_retention_policy('trends_uint', drop_created_before => INTERVAL '365 days', if_not_exists => TRUE);
