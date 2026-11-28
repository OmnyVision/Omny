SELECT remove_retention_policy('history', if_exists => TRUE);
SELECT remove_retention_policy('history_uint', if_exists => TRUE);
SELECT remove_retention_policy('history_str', if_exists => TRUE);
SELECT remove_retention_policy('history_text', if_exists => TRUE);
SELECT remove_retention_policy('history_log', if_exists => TRUE);
SELECT remove_retention_policy('trends', if_exists => TRUE);
SELECT remove_retention_policy('trends_uint', if_exists => TRUE);
