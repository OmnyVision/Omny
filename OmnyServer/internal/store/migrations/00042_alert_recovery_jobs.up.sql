-- An opening event may already have expired when its problem recovers.
ALTER TABLE alert_event_jobs ADD COLUMN recovery_of bigint
    CHECK (recovery_of > 0 AND recovery_of <> eventid);
CREATE UNIQUE INDEX alert_job_recovery_once ON alert_event_jobs(recovery_of)
    WHERE recovery_of IS NOT NULL;
