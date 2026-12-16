-- All seven policy targets partition on bigint Unix seconds. Register the
-- clock before 00013 schedules jobs, also on installations already past 00023.
CREATE FUNCTION omny_epoch_seconds() RETURNS bigint
LANGUAGE sql STABLE AS $$ SELECT floor(extract(epoch FROM now()))::bigint $$;

SELECT set_integer_now_func(
    format('%I.%I', hypertable_schema, hypertable_name)::regclass,
    format('%I.omny_epoch_seconds', current_schema())::regproc
)
FROM timescaledb_information.dimensions
WHERE hypertable_schema = current_schema() AND column_name = 'clock'
  AND hypertable_name IN ('history', 'history_uint', 'history_str', 'history_text',
                          'history_log', 'trends', 'trends_uint')
  AND integer_now_func IS NULL;
