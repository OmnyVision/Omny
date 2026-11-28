-- Template inheritance
CREATE TABLE template_links (
    linkid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    templateid bigint NOT NULL REFERENCES templates(templateid) ON DELETE CASCADE,
    parent_templateid bigint NOT NULL REFERENCES templates(templateid) ON DELETE CASCADE
);

-- Auto-registration rules for active agents
CREATE TABLE autoreg_host (
    autoreg_hostid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    host_metadata text NOT NULL DEFAULT '',
    host_templateid bigint REFERENCES templates(templateid) ON DELETE SET NULL
);

-- Network discovery
CREATE TABLE discovery_rule (
    druleid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    iprange text NOT NULL,
    delay text NOT NULL DEFAULT '1h',
    status integer NOT NULL DEFAULT 0
);

CREATE TABLE dchecks (
    dcheckid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    druleid bigint NOT NULL REFERENCES discovery_rule(druleid) ON DELETE CASCADE,
    type integer NOT NULL DEFAULT 0,
    key_ text NOT NULL DEFAULT '',
    ports text NOT NULL DEFAULT ''
);

CREATE TABLE dhosts (
    dhostid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    druleid bigint NOT NULL REFERENCES discovery_rule(druleid) ON DELETE CASCADE,
    ip text NOT NULL,
    status integer NOT NULL DEFAULT 0,
    lastup bigint NOT NULL DEFAULT 0,
    lastdown bigint NOT NULL DEFAULT 0,
    UNIQUE (druleid, ip)
);

-- Low-level discovery
CREATE TABLE lld_rule (
    lld_ruleid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hostid bigint NOT NULL REFERENCES hosts(hostid) ON DELETE CASCADE,
    name text NOT NULL,
    key_ text NOT NULL,
    type integer NOT NULL DEFAULT 0,
    delay text NOT NULL DEFAULT '1h',
    status integer NOT NULL DEFAULT 0
);

CREATE TABLE item_discovery (
    itemdiscoveryid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    itemid bigint NOT NULL REFERENCES items(itemid) ON DELETE CASCADE,
    parent_itemid bigint NOT NULL REFERENCES items(itemid) ON DELETE CASCADE,
    key_ text NOT NULL
);
