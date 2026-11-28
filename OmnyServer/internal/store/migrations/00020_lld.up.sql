-- Low-Level Discovery (LLD): prototypes, filters, overrides, discovered objects, runs.

ALTER TABLE lld_rule ADD COLUMN grace_period integer NOT NULL DEFAULT 1800;
ALTER TABLE lld_rule ADD COLUMN created_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE lld_rule ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();

CREATE TABLE item_prototypes (
    prototypeid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lld_ruleid bigint NOT NULL REFERENCES lld_rule(lld_ruleid) ON DELETE CASCADE,
    name text NOT NULL,
    key_ text NOT NULL,
    value_type integer NOT NULL DEFAULT 0,
    delay text NOT NULL DEFAULT '30',
    units text NOT NULL DEFAULT '',
    history text NOT NULL DEFAULT '90d',
    trends text NOT NULL DEFAULT '365d'
);

CREATE TABLE trigger_prototypes (
    prototypeid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lld_ruleid bigint NOT NULL REFERENCES lld_rule(lld_ruleid) ON DELETE CASCADE,
    name text NOT NULL,
    expression text NOT NULL,
    priority integer NOT NULL DEFAULT 0
);

CREATE TABLE lld_filters (
    filterid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lld_ruleid bigint NOT NULL REFERENCES lld_rule(lld_ruleid) ON DELETE CASCADE,
    macro text NOT NULL,
    operator text NOT NULL,
    pattern text NOT NULL
);

CREATE TABLE lld_overrides (
    overrideid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lld_ruleid bigint NOT NULL REFERENCES lld_rule(lld_ruleid) ON DELETE CASCADE,
    condition jsonb NOT NULL DEFAULT '{}'::jsonb,
    operation jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE discovered_objects (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lld_ruleid bigint NOT NULL REFERENCES lld_rule(lld_ruleid) ON DELETE CASCADE,
    discovery_key text NOT NULL,
    macro_values jsonb NOT NULL DEFAULT '{}'::jsonb,
    generation integer NOT NULL DEFAULT 0,
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen timestamptz NOT NULL DEFAULT now(),
    state text NOT NULL DEFAULT 'active',
    UNIQUE (lld_ruleid, discovery_key)
);

CREATE TABLE lld_runs (
    runid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    lld_ruleid bigint NOT NULL REFERENCES lld_rule(lld_ruleid) ON DELETE CASCADE,
    created integer NOT NULL DEFAULT 0,
    updated integer NOT NULL DEFAULT 0,
    stale integer NOT NULL DEFAULT 0,
    removed integer NOT NULL DEFAULT 0,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX idx_lld_runs_rule ON lld_runs (lld_ruleid, runid DESC);
