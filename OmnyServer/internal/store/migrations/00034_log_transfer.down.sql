DROP TRIGGER guard_log_host_delete ON hosts;
DROP FUNCTION guard_log_host_delete();
ALTER TABLE logs_route DROP COLUMN hold_host_deletes;
ALTER TABLE logs_route DROP COLUMN installation_id;
