-- NULL ownership is intentional for ordinary rules and unidentified legacy rows.
ALTER TABLE triggers
    ADD COLUMN discovery_objectid bigint REFERENCES discovered_objects(id) ON DELETE CASCADE,
    ADD COLUMN discovery_prototypeid bigint REFERENCES trigger_prototypes(prototypeid) ON DELETE CASCADE,
    ADD CONSTRAINT trigger_discovery_owner CHECK (
        (discovery_objectid IS NULL AND discovery_prototypeid IS NULL) OR
        (discovery_objectid IS NOT NULL AND discovery_prototypeid IS NOT NULL AND templateid IS NULL)
    );

CREATE UNIQUE INDEX trigger_discovery_identity
    ON triggers(discovery_objectid, discovery_prototypeid)
    WHERE discovery_objectid IS NOT NULL;
CREATE INDEX trigger_discovery_prototype ON triggers(discovery_prototypeid)
    WHERE discovery_prototypeid IS NOT NULL;

-- Run before starting workers. Text matches are candidates for operator
-- review only: a manual trigger can have exactly the same expression.
CREATE VIEW lld_trigger_candidates AS
SELECT p.lld_ruleid, p.prototypeid, o.id AS objectid, t.triggerid, t.status,
       count(*) OVER (PARTITION BY p.prototypeid,o.id) AS candidates
FROM trigger_prototypes p JOIN discovered_objects o USING(lld_ruleid)
CROSS JOIN LATERAL (
    SELECT string_agg(coalesce(o.macro_values->>part[1],part[1]),'' ORDER BY pos) AS expanded
    FROM regexp_matches(p.expression,'(\{#[^{}]+\}|[^{]+|\{)','g') WITH ORDINALITY AS tokens(part,pos)
) x
JOIN triggers t ON t.expression=x.expanded
WHERE t.templateid IS NULL AND t.discovery_objectid IS NULL;
