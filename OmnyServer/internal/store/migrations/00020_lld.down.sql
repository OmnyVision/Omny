DROP TABLE IF EXISTS lld_runs;
DROP TABLE IF EXISTS discovered_objects;
DROP TABLE IF EXISTS lld_overrides;
DROP TABLE IF EXISTS lld_filters;
DROP TABLE IF EXISTS trigger_prototypes;
DROP TABLE IF EXISTS item_prototypes;
ALTER TABLE lld_rule DROP COLUMN updated_at;
ALTER TABLE lld_rule DROP COLUMN created_at;
ALTER TABLE lld_rule DROP COLUMN grace_period;
