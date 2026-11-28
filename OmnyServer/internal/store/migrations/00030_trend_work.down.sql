DROP FUNCTION confirm_trend_hour(integer,bigint,bigint,bigint);
DROP VIEW trend_work_status;
DROP TABLE trend_work, trend_cursor, trend_hour_counts, trend_cleanup;
ALTER TABLE trends DROP COLUMN value_sum;
ALTER TABLE trends_uint DROP COLUMN value_sum;
ALTER TABLE trends_daily DROP COLUMN value_sum;
ALTER TABLE trends_daily_uint DROP COLUMN value_sum;
ALTER TABLE trends_weekly DROP COLUMN value_sum;
ALTER TABLE trends_weekly_uint DROP COLUMN value_sum;
