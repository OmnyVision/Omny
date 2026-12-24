CREATE INDEX items_dependent_master ON items(master_itemid,itemid) WHERE type=18;

-- An epoch also distinguishes a move away and back to the same parent.
ALTER TABLE items ADD COLUMN dependent_version bigint NOT NULL DEFAULT 0;
CREATE FUNCTION bump_dependent_version() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.dependent_version := OLD.dependent_version + 1;
    DELETE FROM preprocessing_state WHERE item_id=OLD.itemid AND state_key LIKE 'dependent:%';
    RETURN NEW;
END $$;
CREATE TRIGGER dependent_rule_change BEFORE UPDATE ON items
FOR EACH ROW WHEN ((OLD.type=18 OR NEW.type=18) AND
    (OLD.master_itemid,OLD.type,OLD.hostid,OLD.proxy_id,OLD.status,OLD.value_type,OLD.preprocessing)
    IS DISTINCT FROM
    (NEW.master_itemid,NEW.type,NEW.hostid,NEW.proxy_id,NEW.status,NEW.value_type,NEW.preprocessing))
EXECUTE FUNCTION bump_dependent_version();

CREATE TABLE dependent_inputs (
    input_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id bigint NOT NULL,
    sample_id text UNIQUE,
    parent_input bigint,
    clock bigint NOT NULL,
    ns integer NOT NULL,
    value_type integer NOT NULL,
    payload jsonb,
    path bigint[],
    remaining bigint NOT NULL CHECK (remaining >= 0),
    UNIQUE(parent_input,source_id),
    CHECK ((remaining=0) = (payload IS NULL))
);
CREATE TABLE dependent_work (
    input_id bigint NOT NULL REFERENCES dependent_inputs,
    target_id bigint NOT NULL,
    rule_version bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    attempt bigint NOT NULL DEFAULT 0,
    reason text NOT NULL DEFAULT '',
    outcome text CHECK (outcome IN ('stored','dropped','invalid_rule','invalid_value','changed','cycle','depth','invalid_source')),
    PRIMARY KEY(input_id,target_id)
);
ALTER TABLE dependent_inputs ADD FOREIGN KEY(parent_input,source_id) REFERENCES dependent_work(input_id,target_id);
CREATE INDEX dependent_ready ON dependent_work(available_at,input_id) WHERE outcome IS NULL;
CREATE INDEX dependent_order ON dependent_work(target_id,input_id) WHERE outcome IS NULL;
