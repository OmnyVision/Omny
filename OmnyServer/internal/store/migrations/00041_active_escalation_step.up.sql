ALTER TABLE alerts ADD COLUMN active_step_id bigint
    REFERENCES escalation_steps(stepid) ON DELETE SET NULL;

CREATE INDEX alerts_active_step_idx ON alerts(active_step_id) WHERE active_step_id IS NOT NULL;
